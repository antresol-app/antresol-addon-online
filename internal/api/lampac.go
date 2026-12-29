package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/antresol-app/antresol-addon-online/internal/boot"
	"github.com/antresol-app/antresol-addon-online/internal/lampacconf"
	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// LampacSettings is «Настройки»'s Lampac part (*boot.Booted): the
// address and account, the waits, and the choice of sources.
type LampacSettings interface {
	LampacView(ctx context.Context) (boot.LampacView, error)
	SaveLampac(ctx context.Context, in boot.LampacSave) error
	CheckLampac(ctx context.Context, in boot.LampacSave) (boot.CheckResult, error)
	Sources(ctx context.Context) (boot.SourcesView, error)
	SaveSources(ctx context.Context, in boot.SourcesSave) error
	Conf() (lampacconf.View, error)
	SaveConfSource(ctx context.Context, in lampacconf.SourceSave) (unlisted bool, err error)
	RemoveConfSource(name string) error
	SaveConfProxy(in lampacconf.ProxySave) error
}

// getLampac: GET /api/admin/lampac — the saved address (no query), where
// the one in force comes from, the account's key (never its value), the
// waits.
func (a *API) getLampac(w http.ResponseWriter, r *http.Request) {
	v, err := a.d.Lampac.LampacView(r.Context())
	if err != nil {
		internalErr(w, r, "lampac settings", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, v)
}

// putLampac: PUT /api/admin/lampac {url, authKey, authValue?, timeout,
// sourcesWait} — checked, saved and applied at once (the service is
// rebuilt on a new address); 422 with a message for a value refused.
func (a *API) putLampac(w http.ResponseWriter, r *http.Request) {
	var in boot.LampacSave
	if !decode(w, r, &in) {
		return
	}
	if err := a.d.Lampac.SaveLampac(r.Context(), in); err != nil {
		settingsErr(w, r, "lampac settings", err)
		return
	}
	a.getLampac(w, r)
}

// checkLampac: POST /api/admin/lampac/check {url, authKey, authValue?,
// timeout, sourcesWait} — a real request to Lampac with these values (not
// saved): {result: ok|auth|down|error, sources}; 422 for a value refused.
func (a *API) checkLampac(w http.ResponseWriter, r *http.Request) {
	var in boot.LampacSave
	if !decode(w, r, &in) {
		return
	}
	res, err := a.d.Lampac.CheckLampac(r.Context(), in)
	if err != nil {
		settingsErr(w, r, "lampac check", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, res)
}

// getSources: GET /api/admin/lampac/sources — Lampac's sources with the
// admin's choice; 503 when there is no Lampac or it does not answer.
func (a *API) getSources(w http.ResponseWriter, r *http.Request) {
	v, err := a.d.Lampac.Sources(r.Context())
	switch {
	case errors.Is(err, boot.ErrNoLampac):
		writeErr(w, r, http.StatusServiceUnavailable, online.ErrUnavailable.Error())
	case err != nil:
		onlineErr(w, r, err)
	default:
		addonkit.WriteJSON(w, http.StatusOK, v)
	}
}

// putSources: PUT /api/admin/lampac/sources {order, off} — saved and
// applied to the next list.
func (a *API) putSources(w http.ResponseWriter, r *http.Request) {
	var in boot.SourcesSave
	if !decode(w, r, &in) {
		return
	}
	if err := a.d.Lampac.SaveSources(r.Context(), in); err != nil {
		settingsErr(w, r, "lampac sources", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getConf: GET /api/admin/lampac/conf — what Lampac's own init.conf says of
// its sources' accounts and of the proxy, never a password or a token;
// {state: "none"} without the folder shared with Lampac.
func (a *API) getConf(w http.ResponseWriter, r *http.Request) { a.writeConf(w, r, false) }

func (a *API) writeConf(w http.ResponseWriter, r *http.Request, unlisted bool) {
	v, err := a.d.Lampac.Conf()
	if err != nil {
		internalErr(w, r, "lampac's own settings", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, struct {
		lampacconf.View
		Unlisted bool `json:"unlisted,omitempty"`
	}{v, unlisted})
}

// putConfSource: PUT /api/admin/lampac/conf/source {name, kind, login,
// secret?, proxy} — written into init.conf; answers as getConf, with
// unlisted: true for a name Lampac does not list (it may be misspelled).
func (a *API) putConfSource(w http.ResponseWriter, r *http.Request) {
	var in lampacconf.SourceSave
	if !decode(w, r, &in) {
		return
	}
	unlisted, err := a.d.Lampac.SaveConfSource(r.Context(), in)
	a.confSaved(w, r, unlisted, err)
}

// deleteConfSource: DELETE /api/admin/lampac/conf/source/{name}.
func (a *API) deleteConfSource(w http.ResponseWriter, r *http.Request) {
	a.confSaved(w, r, false, a.d.Lampac.RemoveConfSource(r.PathValue("name")))
}

// putConfProxy: PUT /api/admin/lampac/conf/proxy {url, username, password?};
// an empty url removes the proxy.
func (a *API) putConfProxy(w http.ResponseWriter, r *http.Request) {
	var in lampacconf.ProxySave
	if !decode(w, r, &in) {
		return
	}
	a.confSaved(w, r, false, a.d.Lampac.SaveConfProxy(in))
}

func (a *API) confSaved(w http.ResponseWriter, r *http.Request, unlisted bool, err error) {
	if err != nil {
		settingsErr(w, r, "lampac's own settings", err)
		return
	}
	a.writeConf(w, r, unlisted)
}

func settingsErr(w http.ResponseWriter, r *http.Request, what string, err error) {
	var se *boot.SettingsError
	if errors.As(err, &se) {
		writeErr(w, r, http.StatusUnprocessableEntity, se.Msg)
		return
	}
	var ce *lampacconf.Error
	if errors.As(err, &ce) {
		writeErr(w, r, http.StatusUnprocessableEntity, ce.Msg)
		return
	}
	internalErr(w, r, what, err)
}
