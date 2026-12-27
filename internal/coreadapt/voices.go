package coreadapt

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
	"github.com/antresol-app/antresol/addonkit"
)

// Voices is the server's voice-over memory (online.VoiceMemory), permission
// progress. A small client of its own: the addonkit this builds on has no
// calls for it. A server without the routes answers 404.
type Voices struct {
	base, token string
	http        *http.Client
}

// voiceWait bounds one call: playing and offering go on without the memory.
const voiceWait = 700 * time.Millisecond

// NewVoices is the memory of the server env names.
func NewVoices(env addonkit.Env) *Voices {
	return &Voices{base: strings.TrimSuffix(env.CoreURL, "/") + "/api/addon-core/v1", token: env.Token,
		// a redirect is the server's answer: the token must not follow it
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// MatchVoice is POST /voices/match.
func (v *Voices) MatchVoice(ctx context.Context, userID int64, tmdbID int, names []online.VoiceName) (string, int, error) {
	var out struct {
		Habit *online.VoiceName `json:"habit"`
		Index int               `json:"index"`
	}
	err := v.post(ctx, "/voices/match", map[string]any{"userId": userID, "tmdbId": tmdbID, "voices": names}, &out)
	if err != nil || out.Habit == nil {
		return "", -1, err
	}
	return out.Habit.Voice, out.Index, nil
}

// VoiceWatched is POST /voices/watched.
func (v *Voices) VoiceWatched(ctx context.Context, w online.VoiceWatched) error {
	return v.post(ctx, "/voices/watched", w, nil)
}

func (v *Voices) post(ctx context.Context, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, voiceWait)
	defer cancel()
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+v.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &addonkit.APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out)
}
