package main

type Timestamps struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type SpotifyData struct {
	Song        string     `json:"song"`
	Artist      string     `json:"artist"`
	Album       string     `json:"album,omitempty"`
	AlbumArtURL string     `json:"album_art_url"`
	TrackID     string     `json:"track_id"`
	Timestamps  Timestamps `json:"timestamps"`
}

type DesktopState struct {
	Workspace string `json:"workspace"`
	Activity  string `json:"activity"`
	App       string `json:"app"`
	ScreenOn  bool   `json:"screen_on"`
}

type PresencePayload struct {
	Kind      string        `json:"kind"`
	Status    string        `json:"status"` // "online" | "idle"
	Online    bool          `json:"online"`
	Spotify   *SpotifyData  `json:"spotify"`
	Desktop   *DesktopState `json:"desktop"`
	UpdatedAt int64         `json:"updated_at"`
}

type IncomingMessage struct {
	Kind   string `json:"kind"`
	Active bool   `json:"active"`
}

type MediaInfo struct {
	PlayerName string `json:"player_name"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	Playing    bool   `json:"playing"`
}

type CurrentState struct {
	AgentID      string     `json:"agent_id"`
	ObservedAtMs int64      `json:"observed_at_ms"`
	AppID        string     `json:"app_id"`
	Title        string     `json:"title"`
	Workspace    string     `json:"workspace"`
	IsIdle       bool       `json:"is_idle"`
	Media        *MediaInfo `json:"media,omitempty"`
}
