export interface User {
  id: string;
  name: string;
  username?: string;
  picture?: string;
}

export interface StationInfo {
  id: string;
  label: string;
  bit: number;
  count: number;
}

export interface Track {
  id: number;
  unique_id: string;
  mime_type: string;
  file_name: string;
  size_bytes: number;
  title: string;
  artist?: string;
  album?: string;
  duration?: number;
  has_lyrics: boolean;
  stream_url?: string;
  stream_mime?: string;
  cover_url?: string;
  lyrics_url?: string;
  liked_by?: string[];
  gain_db?: number;
  station_mask?: number;
  created_at: number;
}

export interface RadioSnapshot {
  status: "play" | "stop" | "loading";
  loading_next?: boolean;
  started_at_ms: number;
  elapsed: number;
  duration: number;
  server_now_ms: number;
  station?: string;
  stations?: StationInfo[];
  track?: Track | null;
  next_track?: Track | null;
  history_ids?: number[];
  request_ids?: number[];
}

export interface QueueState {
  history: Track[];
  current: Track | null;
  requests: Track[];
}

export interface ChatMessage {
  id: number;
  user_id: string;
  user_name: string;
  user_picture?: string;
  kind: "chat" | "system";
  body: string;
  created_at: number;
}
