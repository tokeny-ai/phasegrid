package taskcollab

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	StorageDriverLocalFS = "localfs"
	StorageDriverS3      = "s3"
)

// ObjectStore abstracts binary attachment persistence across local disk and S3-compatible object storage.
type ObjectStore interface {
	Driver() string
	// Put streams exactly size bytes from body. payloadSHA256 is the lowercase hex SHA-256 of
	// those bytes, computed by the caller beforehand so S3 can sign the payload without buffering it.
	Put(ctx context.Context, tenantID, key, contentType string, body io.Reader, size int64, payloadSHA256 string) error
	Get(ctx context.Context, tenantID, key string) (io.ReadCloser, int64, error)
	Delete(ctx context.Context, tenantID, key string) error
	// List calls fn for every stored object, in ascending tenant/key order (one tenant's objects are
	// contiguous). fn may Delete the object it is given; a non-nil error from fn stops the listing.
	List(ctx context.Context, fn func(StoredObject) error) error
}

// StoredObject is one blob reported by ObjectStore.List.
type StoredObject struct {
	TenantID string
	Key      string
	ModTime  time.Time
}

// validateTenantSegment ensures tenantID is a single safe directory/prefix segment with no traversal.
func validateTenantSegment(tenantID string) error {
	if tenantID == "" || tenantID == "." || tenantID == ".." || len(tenantID) > 128 {
		return errors.New("taskcollab: invalid tenant storage segment")
	}
	for i := 0; i < len(tenantID); i++ {
		c := tenantID[i]
		isSafe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !isSafe {
			return fmt.Errorf("taskcollab: unsafe character in tenant segment %q", tenantID)
		}
	}
	return nil
}

// validateStorageKey ensures a relative storage key cannot escape the tenant root via path traversal.
func validateStorageKey(key string) (string, error) {
	if key == "" || len(key) > 512 {
		return "", errors.New("taskcollab: invalid storage key length")
	}
	if strings.ContainsAny(key, "\\\x00:") || strings.HasPrefix(key, "/") {
		return "", fmt.Errorf("taskcollab: unsafe storage key %q", key)
	}
	parts := strings.Split(key, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("taskcollab: path traversal rejected in storage key %q", key)
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if c < 0x20 || c == 0x7f {
				return "", fmt.Errorf("taskcollab: control byte rejected in storage key %q", key)
			}
		}
	}
	cleaned := path.Clean(key)
	if cleaned != key || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("taskcollab: non-canonical storage key %q", key)
	}
	return cleaned, nil
}

// ============================================================================
// LocalFSStore: <DataDir>/attachments/<tenantId>/<storageKey>
// ============================================================================

// LocalFSStore persists attachments on local disk with strict path-traversal containment.
type LocalFSStore struct {
	baseDir string
}

// NewLocalFSStore constructs a LocalFSStore rooted at baseDir (defaults to ./data/attachments).
func NewLocalFSStore(baseDir string) (*LocalFSStore, error) {
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		dir = filepath.Join(".", "data", "attachments")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("taskcollab: resolve localfs root: %w", err)
	}
	return &LocalFSStore{baseDir: filepath.Clean(abs)}, nil
}

func (s *LocalFSStore) Driver() string { return StorageDriverLocalFS }

// BaseDir returns the resolved absolute root directory of this store.
func (s *LocalFSStore) BaseDir() string { return s.baseDir }

func (s *LocalFSStore) resolvePath(tenantID, key string) (string, error) {
	if err := validateTenantSegment(tenantID); err != nil {
		return "", err
	}
	cleanKey, err := validateStorageKey(key)
	if err != nil {
		return "", err
	}
	tenantRoot := filepath.Clean(filepath.Join(s.baseDir, tenantID))
	if err := ensureStrictlyWithin(s.baseDir, tenantRoot); err != nil {
		return "", err
	}
	target := filepath.Clean(filepath.Join(tenantRoot, filepath.FromSlash(cleanKey)))
	if err := ensureStrictlyWithin(tenantRoot, target); err != nil {
		return "", err
	}
	return target, nil
}

func ensureStrictlyWithin(parentDir, childPath string) error {
	rel, err := filepath.Rel(parentDir, childPath)
	if err != nil {
		return err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("taskcollab: path %q escapes storage root", childPath)
	}
	return nil
}

func (s *LocalFSStore) Put(ctx context.Context, tenantID, key, _ string, body io.Reader, size int64, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := s.resolvePath(tenantID, key)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("taskcollab: mkdir attachment dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".phg-att-*")
	if err != nil {
		return fmt.Errorf("taskcollab: create temp attachment: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := io.CopyN(tmp, body, size); err != nil {
		cleanupTmp()
		return fmt.Errorf("taskcollab: write attachment: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("taskcollab: close temp attachment: %w", err)
	}
	_ = os.Chmod(tmpName, 0o640)
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("taskcollab: commit attachment file: %w", err)
	}
	return nil
}

func (s *LocalFSStore) Get(ctx context.Context, tenantID, key string) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	target, err := s.resolvePath(tenantID, key)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if st.IsDir() {
		_ = f.Close()
		return nil, 0, os.ErrNotExist
	}
	return f, st.Size(), nil
}

func (s *LocalFSStore) Delete(ctx context.Context, tenantID, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := s.resolvePath(tenantID, key)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *LocalFSStore) List(ctx context.Context, fn func(StoredObject) error) error {
	tenants, err := os.ReadDir(s.baseDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, te := range tenants {
		if !te.IsDir() || validateTenantSegment(te.Name()) != nil {
			continue
		}
		root := filepath.Join(s.baseDir, te.Name())
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			return fn(StoredObject{TenantID: te.Name(), Key: filepath.ToSlash(rel), ModTime: info.ModTime()})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// S3Store: Pure stdlib AWS Signature V4 (Aliyun OSS / MinIO / AWS S3)
// ============================================================================

// S3Config holds S3-compatible object storage connection parameters.
type S3Config struct {
	Endpoint    string
	Bucket      string
	Region      string
	AccessKey   string
	SecretKey   string
	VirtualHost bool
	HTTPClient  *http.Client
	NowFunc     func() time.Time
}

// LoadS3ConfigFromEnv reads PHG_S3_* environment variables.
func LoadS3ConfigFromEnv() S3Config {
	endpoint := strings.TrimSpace(os.Getenv("PHG_S3_ENDPOINT"))
	region := strings.TrimSpace(os.Getenv("PHG_S3_REGION"))
	if region == "" {
		region = "us-east-1"
	}
	// Aliyun OSS requires virtual-hosted-style addressing by default unless PHG_S3_PATH_STYLE=true.
	virtualHost := strings.Contains(strings.ToLower(endpoint), "aliyuncs.com")
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("PHG_S3_PATH_STYLE"))); v == "1" || v == "true" {
		virtualHost = false
	} else if v := strings.ToLower(strings.TrimSpace(os.Getenv("PHG_S3_VIRTUAL_HOST"))); v == "1" || v == "true" {
		virtualHost = true
	}
	return S3Config{
		Endpoint:    endpoint,
		Bucket:      strings.TrimSpace(os.Getenv("PHG_S3_BUCKET")),
		Region:      region,
		AccessKey:   strings.TrimSpace(os.Getenv("PHG_S3_ACCESS_KEY")),
		SecretKey:   strings.TrimSpace(os.Getenv("PHG_S3_SECRET_KEY")),
		VirtualHost: virtualHost,
	}
}

// S3Store implements ObjectStore using pure Go stdlib AWS Signature V4 signing.
type S3Store struct {
	endpointURL *url.URL
	bucket      string
	region      string
	accessKey   string
	secretKey   string
	virtualHost bool
	client      *http.Client
	nowFunc     func() time.Time
}

// NewS3Store validates S3Config and builds a zero-dependency SigV4 S3Store.
func NewS3Store(cfg S3Config) (*S3Store, error) {
	rawEP := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if rawEP == "" {
		return nil, errors.New("taskcollab: PHG_S3_ENDPOINT is required for s3 storage driver")
	}
	if !strings.Contains(rawEP, "://") {
		rawEP = "https://" + rawEP
	}
	parsed, err := url.Parse(rawEP)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("taskcollab: invalid PHG_S3_ENDPOINT %q", cfg.Endpoint)
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, errors.New("taskcollab: PHG_S3_BUCKET is required for s3 storage driver")
	}
	if strings.TrimSpace(cfg.AccessKey) == "" || strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, errors.New("taskcollab: PHG_S3_ACCESS_KEY and PHG_S3_SECRET_KEY are required for s3 storage driver")
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	nf := cfg.NowFunc
	if nf == nil {
		nf = func() time.Time { return time.Now().UTC() }
	}
	return &S3Store{
		endpointURL: parsed,
		bucket:      bucket,
		region:      region,
		accessKey:   strings.TrimSpace(cfg.AccessKey),
		secretKey:   strings.TrimSpace(cfg.SecretKey),
		virtualHost: cfg.VirtualHost,
		client:      hc,
		nowFunc:     nf,
	}, nil
}

func (s *S3Store) Driver() string { return StorageDriverS3 }

func (s *S3Store) buildObjectURL(tenantID, key string) (fullURL, hostHeader, canonicalURI string, err error) {
	if err := validateTenantSegment(tenantID); err != nil {
		return "", "", "", err
	}
	cleanKey, err := validateStorageKey(key)
	if err != nil {
		return "", "", "", err
	}
	objKey := tenantID + "/" + cleanKey
	basePath := strings.TrimRight(s.endpointURL.Path, "/")
	host := s.endpointURL.Host
	var rawPath string
	if s.virtualHost {
		host = s.bucket + "." + host
		rawPath = basePath + "/" + objKey
	} else {
		rawPath = basePath + "/" + s.bucket + "/" + objKey
	}
	canonicalURI = awsURIEncodePath(rawPath)
	fullURL = s.endpointURL.Scheme + "://" + host + canonicalURI
	hostHeader = canonicalHostHeader(s.endpointURL.Scheme, host)
	return fullURL, hostHeader, canonicalURI, nil
}

// emptyPayloadSHA256 is the SHA-256 of an empty body, used to sign GET/DELETE requests.
const emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func (s *S3Store) signRequest(req *http.Request, hostHeader, canonicalURI, payloadHash string) {
	now := s.nowFunc().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Host = hostHeader
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headersToSign := map[string]string{
		"host":                 hostHeader,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := strings.TrimSpace(req.Header.Get("Content-Type")); ct != "" {
		headersToSign["content-type"] = ct
	}

	keys := make([]string, 0, len(headersToSign))
	for k := range headersToSign {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(strings.TrimSpace(headersToSign[k]))
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQueryString(req.URL.Query()),
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalReq))
	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKey, credentialScope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
}

func (s *S3Store) Put(ctx context.Context, tenantID, key, contentType string, body io.Reader, size int64, payloadSHA256 string) error {
	fullURL, hostHeader, canonicalURI, err := s.buildObjectURL(tenantID, key)
	if err != nil {
		return err
	}
	// NopCloser: the transport closes request bodies, but body belongs to the caller.
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, fullURL, io.NopCloser(body))
	if err != nil {
		return err
	}
	req.ContentLength = size
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	s.signRequest(req, hostHeader, canonicalURI, payloadSHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("taskcollab: s3 put failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("taskcollab: s3 put status %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
	}
	return nil
}

func (s *S3Store) Get(ctx context.Context, tenantID, key string) (io.ReadCloser, int64, error) {
	fullURL, hostHeader, canonicalURI, err := s.buildObjectURL(tenantID, key)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, 0, err
	}
	s.signRequest(req, hostHeader, canonicalURI, emptyPayloadSHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("taskcollab: s3 get failed: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, 0, os.ErrNotExist
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("taskcollab: s3 get status %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
	}
	return resp.Body, resp.ContentLength, nil
}

func (s *S3Store) Delete(ctx context.Context, tenantID, key string) error {
	fullURL, hostHeader, canonicalURI, err := s.buildObjectURL(tenantID, key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, fullURL, nil)
	if err != nil {
		return err
	}
	s.signRequest(req, hostHeader, canonicalURI, emptyPayloadSHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("taskcollab: s3 delete failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("taskcollab: s3 delete status %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
}

// s3ListMaxBody caps one ListObjectsV2 page (1000 keys of up to 1 KiB each, plus XML overhead).
const s3ListMaxBody = 4 << 20

type s3ListBucketResult struct {
	Contents []struct {
		Key          string    `xml:"Key"`
		LastModified time.Time `xml:"LastModified"`
	} `xml:"Contents"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

// List pages through ListObjectsV2; S3 returns keys in ascending binary order, so each
// tenant prefix is contiguous. Objects outside the <tenant>/<key> layout are skipped.
func (s *S3Store) List(ctx context.Context, fn func(StoredObject) error) error {
	basePath := strings.TrimRight(s.endpointURL.Path, "/")
	host := s.endpointURL.Host
	rawPath := basePath + "/" + s.bucket
	if s.virtualHost {
		host = s.bucket + "." + host
		rawPath = basePath + "/"
	}
	canonicalURI := awsURIEncodePath(rawPath)
	hostHeader := canonicalHostHeader(s.endpointURL.Scheme, host)
	token := ""
	for {
		q := url.Values{"list-type": {"2"}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			s.endpointURL.Scheme+"://"+host+canonicalURI+"?"+canonicalQueryString(q), nil)
		if err != nil {
			return err
		}
		s.signRequest(req, hostHeader, canonicalURI, emptyPayloadSHA256)
		resp, err := s.client.Do(req)
		if err != nil {
			return fmt.Errorf("taskcollab: s3 list failed: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			_ = resp.Body.Close()
			return fmt.Errorf("taskcollab: s3 list status %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
		}
		var page s3ListBucketResult
		err = xml.NewDecoder(io.LimitReader(resp.Body, s3ListMaxBody)).Decode(&page)
		_ = resp.Body.Close()
		if err != nil {
			return fmt.Errorf("taskcollab: s3 list decode: %w", err)
		}
		for _, c := range page.Contents {
			tenantID, key, ok := strings.Cut(c.Key, "/")
			if !ok || validateTenantSegment(tenantID) != nil {
				continue
			}
			if _, err := validateStorageKey(key); err != nil {
				continue
			}
			if err := fn(StoredObject{TenantID: tenantID, Key: key, ModTime: c.LastModified}); err != nil {
				return err
			}
		}
		if !page.IsTruncated || page.NextContinuationToken == "" {
			return nil
		}
		token = page.NextContinuationToken
	}
}

// canonicalQueryString encodes q per SigV4: keys sorted, then values, every byte outside the
// unreserved set percent-encoded (including '/'). The same string is sent as the raw query.
func canonicalQueryString(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(awsURIEncode(k))
			b.WriteByte('=')
			b.WriteString(awsURIEncode(v))
		}
	}
	return b.String()
}

func awsURIEncode(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := range len(s) {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// NewStoreFromEnv initializes either S3Store (when PHG_STORAGE_DRIVER=s3) or LocalFSStore.
func NewStoreFromEnv(dataDir string) (ObjectStore, error) {
	driver := strings.ToLower(strings.TrimSpace(os.Getenv("PHG_STORAGE_DRIVER")))
	if driver == "" {
		driver = StorageDriverLocalFS
	}
	switch driver {
	case StorageDriverS3:
		return NewS3Store(LoadS3ConfigFromEnv())
	case StorageDriverLocalFS:
		base := strings.TrimSpace(dataDir)
		if base == "" {
			base = filepath.Join(".", "data")
		}
		return NewLocalFSStore(filepath.Join(base, "attachments"))
	default:
		return nil, fmt.Errorf("taskcollab: unsupported PHG_STORAGE_DRIVER %q", driver)
	}
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func canonicalHostHeader(scheme, host string) string {
	if scheme == "http" && strings.HasSuffix(host, ":80") {
		return strings.TrimSuffix(host, ":80")
	}
	if scheme == "https" && strings.HasSuffix(host, ":443") {
		return strings.TrimSuffix(host, ":443")
	}
	return host
}

// awsURIEncodePath encodes each segment per AWS SigV4 rules (unreserved: A-Z a-z 0-9 - _ . ~), keeping '/'.
func awsURIEncodePath(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	var b strings.Builder
	b.Grow(len(rawPath) + 16)
	for i := 0; i < len(rawPath); i++ {
		c := rawPath[i]
		if c == '/' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
