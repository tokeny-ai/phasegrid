//go:build deps_pin

package platform

import (
	_ "github.com/coder/websocket"
	_ "github.com/signintech/gopdf"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/image/font/sfnt"
	_ "modernc.org/sqlite"
)
