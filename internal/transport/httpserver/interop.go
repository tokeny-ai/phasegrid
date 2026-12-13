package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/interop"
)

func init() {
	RegisterModule(func(s *Server) {
		s.handle("GET /api/v1/projects/{projectId}/export/xlsx", s.requireAuth("export:read", s.handleExportXLSX))
		s.handle("POST /api/v1/projects/{projectId}/import/xlsx/inspect", s.requireAuth("project:read", s.handleInspectXLSX))
		s.handle("POST /api/v1/projects/{projectId}/import/xlsx", s.requireAuth("task:write", s.handleImportXLSX))
		s.handle("GET /api/v1/projects/{projectId}/export/mspdi", s.requireAuth("export:read", s.handleExportMSPDI))
		s.handle("POST /api/v1/projects/{projectId}/import/mspdi", s.requireAuth("task:write", s.handleImportMSPDI))
	})
}

func (s *Server) interopService() *interop.Service {
	var audit ext.AuditLogger
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		audit = s.deps.Governance.Audit
	}
	var confirmVerifier ext.ConfirmTokenVerifier
	if s.deps.Auth != nil {
		confirmVerifier = s.deps.Auth
	}
	return interop.NewService(interop.Deps{
		DB:              s.deps.DB,
		Project:         s.deps.Project,
		ConfirmVerifier: confirmVerifier,
		Audit:           audit,
		Events:          s.deps.Events,
	})
}

func (s *Server) handleExportXLSX(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	_, role, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "export:read")
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	data, filename, err := s.interopService().ExportXLSX(r.Context(), rc, pid, role)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (s *Server) handleInspectXLSX(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	fileBytes, filename, formFields, err := readInteropUpload(w, r, interop.MaxXLSXUploadBytes)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if strings.HasSuffix(strings.ToLower(filename), ".mpp") {
		errs.WriteError(w, r, errs.New(interop.CodeMPPUnsupported, http.StatusUnprocessableEntity, "MPP_BINARY_UNSUPPORTED", interop.MPPGuidanceMessage))
		return
	}
	sheetName := strings.TrimSpace(formFields["sheetName"])
	if sheetName == "" {
		sheetName = strings.TrimSpace(r.URL.Query().Get("sheetName"))
	}
	res, err := s.interopService().InspectXLSX(r.Context(), rc, pid, fileBytes, sheetName)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleImportXLSX(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	fileBytes, filename, formFields, err := readInteropUpload(w, r, interop.MaxXLSXUploadBytes)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if strings.HasSuffix(strings.ToLower(filename), ".mpp") {
		errs.WriteError(w, r, errs.New(interop.CodeMPPUnsupported, http.StatusUnprocessableEntity, "MPP_BINARY_UNSUPPORTED", interop.MPPGuidanceMessage))
		return
	}
	sheetName := strings.TrimSpace(formFields["sheetName"])
	if sheetName == "" {
		sheetName = strings.TrimSpace(r.URL.Query().Get("sheetName"))
	}
	var mapping map[string]string
	if rawMap := strings.TrimSpace(formFields["mapping"]); rawMap != "" {
		if err := json.Unmarshal([]byte(rawMap), &mapping); err != nil {
			errs.WriteError(w, r, errs.New(interop.CodeInvalidXLSX, http.StatusUnprocessableEntity, "INVALID_MAPPING_JSON", "字段映射参数 mapping 不是合法的 JSON 对象"))
			return
		}
	}
	dryRun := r.URL.Query().Get("dryRun") == "true"
	confirmToken := r.Header.Get("X-PhaseGrid-Confirm-Token")

	res, err := s.interopService().ImportXLSX(r.Context(), rc, pid, fileBytes, sheetName, mapping, dryRun, confirmToken)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if !dryRun && res.NewRev > 0 && s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "xlsx.import", res.NewRev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleExportMSPDI(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	_, role, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "export:read")
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	data, filename, err := s.interopService().ExportMSPDI(r.Context(), rc, pid, role)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (s *Server) handleImportMSPDI(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	fileBytes, filename, formFields, err := readInteropUpload(w, r, interop.MaxMSPDIImportBytes)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if strings.HasSuffix(strings.ToLower(filename), ".mpp") {
		errs.WriteError(w, r, errs.New(interop.CodeMPPUnsupported, http.StatusUnprocessableEntity, "MPP_BINARY_UNSUPPORTED", interop.MPPGuidanceMessage))
		return
	}
	dryRun := r.URL.Query().Get("dryRun") == "true"
	confirmToken := r.Header.Get("X-PhaseGrid-Confirm-Token")
	// importCalendar / importBaseline default to on; "false" leaves that part of the file out.
	optOut := func(key string) bool {
		v := strings.TrimSpace(formFields[key])
		if v == "" {
			v = strings.TrimSpace(r.URL.Query().Get(key))
		}
		return v == "false" || v == "0"
	}
	opts := interop.MSPDIImportOptions{SkipCalendar: optOut("importCalendar"), SkipBaseline: optOut("importBaseline")}

	res, err := s.interopService().ImportMSPDI(r.Context(), rc, pid, fileBytes, dryRun, confirmToken, opts)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if !dryRun && res.NewRev > 0 && s.deps.Collab != nil {
		s.deps.Collab.BroadcastExternalMutation(rc.TenantID, pid, "mspdi.import", res.NewRev)
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

// readInteropUpload accepts either multipart/form-data (field "file") or raw binary request body.
func readInteropUpload(w http.ResponseWriter, r *http.Request, maxFileBytes int64) ([]byte, string, map[string]string, error) {
	fields := make(map[string]string)
	r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes+256*1024)
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(min(maxFileBytes, 8<<20)); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return nil, "", fields, errs.New(interop.CodeFileTooLarge, http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "上传文件大小超出允许上限")
			}
			return nil, "", fields, errs.New(interop.CodeInvalidXLSX, http.StatusUnprocessableEntity, "MALFORMED_MULTIPART", "解析上传表单失败").WithCause(err)
		}
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
			for k, vals := range r.MultipartForm.Value {
				if len(vals) > 0 {
					fields[k] = vals[0]
				}
			}
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			return nil, "", fields, errs.New(interop.CodeInvalidXLSX, http.StatusUnprocessableEntity, "MISSING_FILE_PART", "请上传文件字段 file")
		}
		defer func() { _ = file.Close() }()
		data, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
		if err != nil {
			return nil, "", fields, errs.New(interop.CodeInvalidXLSX, http.StatusUnprocessableEntity, "FILE_READ_FAILED", "读取上传文件失败").WithCause(err)
		}
		if int64(len(data)) > maxFileBytes {
			return nil, "", fields, errs.New(interop.CodeFileTooLarge, http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "上传文件大小超出允许上限")
		}
		name := ""
		if header != nil {
			name = header.Filename
		}
		return data, name, fields, nil
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, maxFileBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, "", fields, errs.New(interop.CodeFileTooLarge, http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "上传文件大小超出允许上限")
		}
		return nil, "", fields, errs.New(interop.CodeInvalidXLSX, http.StatusUnprocessableEntity, "BODY_READ_FAILED", "读取请求体失败").WithCause(err)
	}
	if int64(len(data)) > maxFileBytes {
		return nil, "", fields, errs.New(interop.CodeFileTooLarge, http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "上传文件大小超出允许上限")
	}
	return data, "", fields, nil
}
