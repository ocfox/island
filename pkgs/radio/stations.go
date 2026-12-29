package main

import "strings"

type StationInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Bit   uint16 `json:"bit"`
	Count int    `json:"count"`
}

type stationDef struct {
	id    string
	label string
	bit   uint16
	tags  map[string]struct{}
}

func makeTagSet(tags ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(tags))
	for _, t := range tags {
		m[t] = struct{}{}
	}
	return m
}

var stationDefs = []stationDef{
	{
		id:    "synth",
		label: "Synth",
		bit:   1 << 0,
		tags: makeTagSet(
			"new wave", "synthpop", "post-punk", "darkwave", "cold wave",
			"gothic rock", "deathrock", "synthwave", "italo disco", "hi-nrg",
		),
	},
	{
		id:    "classical",
		label: "古典",
		bit:   1 << 1,
		tags: makeTagSet(
			"classical", "concerto", "orchestral", "classical piano", "opera",
			"early music", "baroque", "chamber music", "choral", "impressionism",
			"neoclassical", "ballet", "romantic",
		),
	},
	{
		id:    "ost",
		label: "OST",
		bit:   1 << 2,
		tags: makeTagSet(
			"soundtrack", "score", "japanese vgm", "japanese classical",
			"easy listening", "exotica",
		),
	},
	{
		id:    "anime",
		label: "动漫",
		bit:   1 << 3,
		tags:  makeTagSet("anime", "bebop"),
	},
	{
		id:    "jpop",
		label: "J-Pop",
		bit:   1 << 4,
		tags: makeTagSet(
			"j-pop", "city pop", "kayōkyoku", "enka", "shibuya-kei",
		),
	},
	{
		id:    "cpop",
		label: "华语",
		bit:   1 << 5,
		tags: makeTagSet(
			"c-pop", "mandopop", "cantopop", "taiwanese pop",
			"chinese rock", "chinese indie", "malay pop", "gufeng",
		),
	},
	{
		id:    "rock",
		label: "摇滚",
		bit:   1 << 6,
		tags: makeTagSet(
			"classic rock", "progressive rock", "psychedelic rock", "blues rock",
			"aor", "soft rock", "yacht rock", "glam rock", "art rock",
		),
	},
	{
		id:    "industrial",
		label: "工业",
		bit:   1 << 7,
		tags: makeTagSet(
			"industrial", "industrial rock", "industrial metal", "nu metal",
			"alternative metal", "ebm", "gothic metal", "neofolk",
		),
	},
	{
		id:    "indie",
		label: "独立",
		bit:   1 << 8,
		tags: makeTagSet(
			"alternative rock", "grunge", "japanese indie",
		),
	},
	{
		id:    "ambient",
		label: "氛围",
		bit:   1 << 9,
		tags: makeTagSet(
			"dream pop", "slowcore", "trip hop", "downtempo", "ambient",
			"space music", "jazz rap", "j-rap",
		),
	},
	{
		id:    "ethereal",
		label: "空灵",
		bit:   1 << 10,
		tags:  makeTagSet("ethereal"),
	},
}

func computeStationMask(genres string) uint16 {
	genres = strings.TrimSpace(genres)
	if genres == "" {
		return 0
	}
	var mask uint16
	for _, raw := range strings.Split(genres, ",") {
		g := strings.ToLower(strings.TrimSpace(raw))
		if g == "" {
			continue
		}
		for _, def := range stationDefs {
			if _, ok := def.tags[g]; ok {
				mask |= def.bit
			}
		}
	}
	return mask
}

func stationBit(id string) uint16 {
	for _, def := range stationDefs {
		if def.id == id {
			return def.bit
		}
	}
	return 0
}

func normalizeStationID(id string) string {
	id = strings.TrimSpace(strings.ToLower(id))
	if id == "" || id == "all" {
		return "all"
	}
	for _, def := range stationDefs {
		if def.id == id {
			return def.id
		}
	}
	return "all"
}

func buildStationInfos(tracks []Track) []StationInfo {
	counts := make([]int, len(stationDefs))
	visible := 0
	for _, t := range tracks {
		if t.Hidden {
			continue
		}
		visible++
		m := computeStationMask(t.Genres)
		for i, def := range stationDefs {
			if m&def.bit != 0 {
				counts[i]++
			}
		}
	}
	out := make([]StationInfo, 0, len(stationDefs)+1)
	out = append(out, StationInfo{
		ID:    "all",
		Label: "全部",
		Bit:   0,
		Count: visible,
	})
	for i, def := range stationDefs {
		out = append(out, StationInfo{
			ID:    def.id,
			Label: def.label,
			Bit:   def.bit,
			Count: counts[i],
		})
	}
	return out
}
