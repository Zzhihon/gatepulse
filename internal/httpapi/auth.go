package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Zzhihon/gatepulse/internal/config"
)

const sessionCookieName = "gatepulse_session"

type authenticator struct {
	cfg    config.AuthConfig
	secret []byte
}

func newAuthenticator(cfg config.AuthConfig) *authenticator {
	sec := []byte(strings.TrimSpace(cfg.SessionSecret))
	if len(sec) < 16 {
		sec = make([]byte, 32)
		_, _ = rand.Read(sec)
	}
	return &authenticator{cfg: cfg, secret: sec}
}

func (a *authenticator) VerifyCredentials(username, password string) bool {
	if subtle.ConstantTimeCompare([]byte(username), []byte(a.cfg.AdminUsername)) != 1 {
		return false
	}
	if a.cfg.AdminPasswordHash != "" {
		return bcrypt.CompareHashAndPassword([]byte(a.cfg.AdminPasswordHash), []byte(password)) == nil
	}
	expected := a.cfg.AdminPassword
	if expected == "" {
		// Safe fallback for local demo runs only when no password was explicitly configured
		expected = "admin"
	}
	return subtle.ConstantTimeCompare([]byte(password), []byte(expected)) == 1
}

func (a *authenticator) IssueCookie(w http.ResponseWriter, username string) {
	exp := time.Now().UTC().Add(24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s|%d", username, exp)
	sig := a.sign(payload)
	token := base64.RawURLEncoding.EncodeToString([]byte(payload + "|" + sig))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.cfg.CookieSecure,
		MaxAge:   86400,
	})
}

func (a *authenticator) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

func (a *authenticator) Actor(r *http.Request) (string, bool) {
	switch a.cfg.Mode {
	case "none":
		return "local-dev", true
	case "header":
		hdr := a.cfg.HeaderUser
		if hdr == "" {
			hdr = "Cf-Access-Authenticated-User-Email"
		}
		if u := strings.TrimSpace(r.Header.Get(hdr)); u != "" {
			return u, true
		}
		return "", false
	default: // local cookie session
		c, err := r.Cookie(sessionCookieName)
		if err != nil || c.Value == "" {
			return "", false
		}
		raw, err := base64.RawURLEncoding.DecodeString(c.Value)
		if err != nil {
			return "", false
		}
		parts := strings.Split(string(raw), "|")
		if len(parts) != 3 {
			return "", false
		}
		user, expStr, sig := parts[0], parts[1], parts[2]
		exp, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil || time.Now().UTC().Unix() > exp {
			return "", false
		}
		want := a.sign(user + "|" + expStr)
		if subtle.ConstantTimeCompare([]byte(sig), []byte(want)) != 1 {
			return "", false
		}
		return user, true
	}
}

func (a *authenticator) sign(payload string) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}
