package dashboardtemplate

import (
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"time"
)

const sessionCookie = "dash_admin_session"

// adminSessionTTL is how long one signed-in operator session lasts.
const adminSessionTTL = 24 * time.Hour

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
	return d.sessionValid(c.Value)
}

// sessionValid reports whether id belongs to a live session in this process.
// Sessions are random and held server-side, so a cookie cannot be derived from
// the admin password and signing out can revoke it.
func (d *dashboard) sessionValid(id string) bool {
	d.sessionsMu.Lock()
	defer d.sessionsMu.Unlock()
	expires, ok := d.sessions[id]
	if !ok {
		return false
	}
	if time.Now().After(expires) {
		delete(d.sessions, id)
		return false
	}
	return true
}

// startSession records a new random session and returns its id and expiry.
func (d *dashboard) startSession() (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(adminSessionTTL)

	d.sessionsMu.Lock()
	defer d.sessionsMu.Unlock()
	if d.sessions == nil {
		d.sessions = make(map[string]time.Time)
	}
	// Drop expired sessions while holding the lock; the map stays small.
	for token, exp := range d.sessions {
		if time.Now().After(exp) {
			delete(d.sessions, token)
		}
	}
	d.sessions[id] = expires
	return id, expires, nil
}

// endSession revokes one session id.
func (d *dashboard) endSession(id string) {
	if id == "" {
		return
	}
	d.sessionsMu.Lock()
	delete(d.sessions, id)
	d.sessionsMu.Unlock()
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

	id, expires, err := d.startSession()
	if err != nil {
		http.Error(w, "could not start a session", http.StatusInternalServerError)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    id,
		Path:     d.mount + "/",
		Expires:  expires,
		MaxAge:   int(adminSessionTTL / time.Second),
		HttpOnly: true,
		Secure:   d.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("HX-Redirect", d.mount+"/")
	w.WriteHeader(http.StatusNoContent)
}

func (d *dashboard) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		d.endSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     d.mount + "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   d.cfg.SecureCookies,
	})
	w.Header().Set("HX-Redirect", d.mount+"/")
	w.WriteHeader(http.StatusNoContent)
}
