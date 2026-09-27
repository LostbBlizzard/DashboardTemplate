package dashboardtemplate

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const sessionCookie = "dash_admin_session"

func (d *dashboard) adminRequired(w http.ResponseWriter, r *http.Request) bool {
	if d.cfg.AdminPassword == "" {
		return true
	}
	if d.validAdminSession(r) {
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = d.templates.ExecuteTemplate(w, "login_fragment.html", shellData{Mount: d.mount, Error: "Sign in required"})
	return false
}

func (d *dashboard) validAdminSession(r *http.Request) bool {
	if d.cfg.AdminPassword == "" {
		return true
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	return verifySessionToken(d.cfg.AdminPassword, c.Value)
}

func signSessionToken(password string) string {
	exp := time.Now().Add(24 * time.Hour).Unix()
	payload := strconv.FormatInt(exp, 10)
	mac := hmac.New(sha256.New, []byte(password))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func verifySessionToken(password, token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	mac := hmac.New(sha256.New, []byte(password))
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(parts[1]))
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}
func (d *dashboard) handleLogin(w http.ResponseWriter, r *http.Request) {
	username := "admin"
	if d.cfg.AdminPassword == "" {
		http.Redirect(w, r, d.mount+"/", http.StatusSeeOther)
		return
	}
	if !d.loginLimiter.Allow(r.Context(), username, clientIP(r)) {
		// Deliberately don't reveal whether the username exists.
		http.Error(w, "invalid credentials", http.StatusTooManyRequests)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pw := r.FormValue("password")
	sh := shellData{Mount: d.mount}
	if pw != d.cfg.AdminPassword {
		sh.Error = "Invalid password"
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = d.templates.ExecuteTemplate(w, "login_fragment.html", sh)
		d.loginLimiter.RecordFailure(r.Context(), username, clientIP(r))
		return
	}
	d.loginLimiter.RecordSuccess(r.Context(), username, clientIP(r))

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    signSessionToken(d.cfg.AdminPassword),
		Path:     d.mount + "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	w.Header().Set("HX-Redirect", d.mount+"/")
	w.WriteHeader(http.StatusNoContent)
}

func (d *dashboard) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     d.mount + "/",
		MaxAge:   -1,
		HttpOnly: true,
	})
	w.Header().Set("HX-Redirect", d.mount+"/")
	w.WriteHeader(http.StatusNoContent)
}
