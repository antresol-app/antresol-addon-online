package online

import "context"

// The server's memory of the voice-over a profile goes on with in a series,
// whatever plays it (POST /voices/…, coreadapt.Voices). It decides what the
// same voice is; a server without it keeps no habit.

// VoiceName is a voice-over as a source names it, with what its name says
// (readVoice).
type VoiceName struct {
	Voice string `json:"voice"`
	Lang  string `json:"lang,omitempty"`
	// Dub: dub | multi | single | original | "".
	Dub string `json:"dub,omitempty"`
}

// VoiceOf is name with what it says of the voice.
func VoiceOf(name string) VoiceName {
	i := readVoice(name)
	if i.Original {
		i.Dub = "original"
	}
	return VoiceName{Voice: name, Lang: i.Lang, Dub: i.Dub}
}

// VoiceWatched is how long a profile has played an episode in one voice in one
// go (POST /voices/watched).
type VoiceWatched struct {
	UserID  int64  `json:"userId"`
	Kind    string `json:"kind"`
	TMDBID  int    `json:"tmdbId"`
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	VoiceName
	// ByHand: the viewer picked the voice.
	ByHand bool `json:"byHand"`
	// Options are the voices there were to choose from, when known.
	Options  []string `json:"options,omitempty"`
	PlayedMs int64    `json:"playedMs"`
}

// VoiceMemory is the server's voice memory.
type VoiceMemory interface {
	// MatchVoice is the voice profile userID goes on with in the series ("":
	// none) and the place of the first of names that is it (-1: none).
	MatchVoice(ctx context.Context, userID int64, tmdbID int, names []VoiceName) (habit string, index int, err error)
	VoiceWatched(ctx context.Context, w VoiceWatched) error
}

// Habit is the voice profile userID goes on with in the series and the place
// of it among names; "" and -1 without one, and when the server does not say.
func (s *Service) Habit(ctx context.Context, userID int64, tmdbID int, names []string) (string, int) {
	if s.Voices == nil || userID <= 0 || tmdbID <= 0 {
		return "", -1
	}
	list := make([]VoiceName, len(names))
	for i, n := range names {
		list[i] = VoiceOf(n)
	}
	habit, i, err := s.Voices.MatchVoice(ctx, userID, tmdbID, list)
	if err != nil || habit == "" || i >= len(names) {
		return "", -1
	}
	return habit, i
}

// habitName is the voice itself, "" without one.
func (s *Service) habitName(ctx context.Context, userID int64, tmdbID int) string {
	if s.Voices == nil || userID <= 0 {
		return ""
	}
	habit, _, err := s.Voices.MatchVoice(ctx, userID, tmdbID, []VoiceName{})
	if err != nil {
		return ""
	}
	return habit
}

// ChoiceNames are the names of a level's voice-over choices.
func ChoiceNames(voices []Choice) []string {
	out := make([]string, len(voices))
	for i, v := range voices {
		out[i] = v.Name
	}
	return out
}
