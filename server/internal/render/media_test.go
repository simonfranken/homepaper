package render

import (
	"image"
	"maps"
	"testing"

	"homepaper/internal/ha"
	"homepaper/internal/store"
)

// Only play/pause and a new track change the frame; position, volume and
// buffering must not cost a refresh (D-024).
func TestMediaUpdates(t *testing.T) {
	const id = "media_player.living_room"
	for _, size := range [][2]int{{2, 1}, {4, 1}, {2, 2}, {4, 2}, {8, 6}} {
		l := store.Layout{Cols: 8, Rows: 6, Widgets: []store.Widget{
			{ID: "m", Kind: "media", W: size[0], H: size[1], Options: map[string]any{"entity": id}}}}
		draw := func(state string, attrs map[string]any) *image.Gray {
			st := demoStates(t)
			e, ok := st.Get(id)
			if !ok {
				t.Fatal("no demo media player")
			}
			e.State = state
			e.Attributes = maps.Clone(e.Attributes)
			maps.Copy(e.Attributes, attrs)
			st.Set(id, &e)
			return Render(l, store.DefaultPanel, st, goldenNow).ToGray()
		}
		base := draw("playing", nil)
		if countDiff(base, draw("playing", map[string]any{"media_position": 93.0, "media_position_updated_at": "2026-11-16T18:43:00Z", "volume_level": 0.7})) != 0 {
			t.Errorf("%v: position or volume changes the frame", size)
		}
		if countDiff(base, draw("buffering", nil)) != 0 {
			t.Errorf("%v: buffering changes the frame", size)
		}
		for name, g := range map[string]*image.Gray{
			"pause": draw("paused", nil),
			"track": draw("playing", map[string]any{"media_title": "Another song"}),
			"idle":  draw("idle", nil),
		} {
			if countDiff(base, g) == 0 {
				t.Errorf("%v: %s doesn't change the frame", size, name)
			}
		}
	}
}

func TestMediaOf(t *testing.T) {
	for _, tc := range []struct {
		state string
		attrs map[string]any
		want  media
	}{
		{"playing", map[string]any{"media_title": "Song", "media_artist": "Band", "media_album_name": "Album", "media_duration": 225.0},
			media{playing: true, title: "Song", by: "Band", album: "Album", length: "3:45"}},
		{"paused", map[string]any{"media_title": "Pilot", "media_series_title": "Show", "media_duration": 3723.4},
			media{title: "Pilot", by: "Show", length: "1:02:03"}},
		{"playing", map[string]any{"media_channel": "Radio 1", "media_duration": 0.0}, media{playing: true, title: "Radio 1"}},
		{"playing", nil, media{playing: true, title: "Playing"}},
		{"idle", map[string]any{"media_title": "Old"}, media{idle: "Nothing playing"}},
		{"off", nil, media{idle: "Off"}},
		{"standby", nil, media{idle: "Standby"}},
	} {
		if got := mediaOf(ha.Entity{State: tc.state, Attributes: tc.attrs}); got != tc.want {
			t.Errorf("%s %v: got %+v, want %+v", tc.state, tc.attrs, got, tc.want)
		}
	}
}

// The cover is pure black and white, in grey mode too, is left out when
// switched off or when there's no room, and never shows on another track.
func TestMediaCover(t *testing.T) {
	const id = "media_player.living_room"
	draw := func(w, h int, opts, attrs map[string]any) *image.Gray {
		st := demoStates(t)
		e, _ := st.Get(id)
		e.Attributes = maps.Clone(e.Attributes)
		maps.Copy(e.Attributes, attrs)
		st.Set(id, &e)
		o := map[string]any{"entity": id}
		maps.Copy(o, opts)
		l := store.Layout{Cols: 8, Rows: 6, Greys: true, Widgets: []store.Widget{{ID: "m", Kind: "media", W: w, H: h, Options: o}}}
		return Render(l, store.Panel{Width: 800, Height: 480, Format: "2bpp"}, st, goldenNow).ToGray()
	}
	off := map[string]any{"cover": false}
	if countDiff(draw(4, 2, nil, nil), draw(4, 2, off, nil)) == 0 {
		t.Error("no cover at 4x2")
	}
	for _, size := range [][2]int{{2, 2}, {4, 1}} {
		if countDiff(draw(size[0], size[1], nil, nil), draw(size[0], size[1], off, nil)) != 0 {
			t.Errorf("cover at %v", size)
		}
	}
	other := map[string]any{"entity_picture": "/another"}
	if countDiff(draw(4, 2, nil, other), draw(4, 2, off, other)) != 0 {
		t.Error("cover of another picture shown")
	}
	g := draw(4, 2, nil, nil)
	for y := 20; y < 140; y++ {
		for x := 20; x < 140; x++ {
			if v := g.GrayAt(x, y).Y; v != 0 && v != 255 {
				t.Fatalf("grey pixel %d in the cover at %d,%d", v, x, y)
			}
		}
	}
}
