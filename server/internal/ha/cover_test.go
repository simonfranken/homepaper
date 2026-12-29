package ha

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const player = "media_player.x"

func playerState(title, picture string) map[string]any {
	return map[string]any{"entity_id": player, "state": "playing",
		"attributes": map[string]any{"media_title": title, "entity_picture": picture}}
}

// coverHA serves one media player, state changes sent through the returned
// channel, and pictures: /pic/ok…, /pic/slow… (until the test ends), others 404.
func coverHA(t *testing.T) (string, chan map[string]any, chan string) {
	t.Helper()
	events, asked := make(chan map[string]any), make(chan string, 20)
	quit := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/pic/", func(w http.ResponseWriter, r *http.Request) {
		asked <- r.URL.Path
		if r.Header.Get("Authorization") != "Bearer t" {
			t.Error("picture fetched without the token")
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/pic/slow"):
			select {
			case <-quit:
			case <-r.Context().Done():
			}
		case strings.HasPrefix(r.URL.Path, "/pic/ok"):
			_ = png.Encode(w, image.NewGray(image.Rect(0, 0, 900, 600)))
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/api/websocket", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		var m map[string]any
		_ = wsjson.Write(ctx, conn, map[string]string{"type": "auth_required"})
		_ = wsjson.Read(ctx, conn, &m)
		_ = wsjson.Write(ctx, conn, map[string]string{"type": "auth_ok"})
		_ = wsjson.Read(ctx, conn, &m) // subscribe_events
		_ = wsjson.Read(ctx, conn, &m) // get_states
		_ = wsjson.Write(ctx, conn, map[string]any{"id": 2, "type": "result", "success": true,
			"result": []any{playerState("one", "/pic/ok1")}})
		for {
			select {
			case s := <-events:
				_ = wsjson.Write(ctx, conn, map[string]any{"id": 1, "type": "event", "event": map[string]any{
					"data": map[string]any{"entity_id": player, "new_state": s}}})
			case <-quit:
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	return srv.URL, events, asked
}

func title(s *Store) string {
	e, _ := s.Get(player)
	return e.Attr("media_title")
}

func shown(s *Store) *image.Gray {
	e, _ := s.Get(player)
	return s.Cover(e)
}

// Covers are fetched only for players on a display. A new track then waits
// for its cover, so listeners never see the title without it.
func TestCoverArrivesWithItsTrack(t *testing.T) {
	url, events, asked := coverHA(t)
	s := runClient(t, url)
	waitUntil(t, "connection", func() bool { return s.Status().Connected })
	events <- playerState("two", "/pic/ok2")
	waitUntil(t, "second track", func() bool { return title(s) == "two" })
	if len(asked) != 0 {
		t.Fatal("fetched a cover nobody shows")
	}

	waitUntil(t, "cover on request", func() bool { return shown(s) != nil })
	if b := shown(s).Bounds(); b.Dx() != CoverSize || b.Dy() != 320 {
		t.Errorf("cover is %v", b)
	}

	bad := make(chan string, 10)
	s.OnChange(func([]string) {
		if shown(s) == nil {
			bad <- title(s)
		}
	})
	events <- playerState("three", "/pic/ok3")
	waitUntil(t, "third track", func() bool { return title(s) == "three" })
	if len(bad) != 0 {
		t.Errorf("%q was shown without its cover", <-bad)
	}
}

// A missing cover doesn't delay the track, and a slow one only so long.
func TestCoverMissingOrSlow(t *testing.T) {
	url, events, asked := coverHA(t)
	s := runClient(t, url)
	waitUntil(t, "first cover", func() bool { return shown(s) != nil })

	start := time.Now()
	events <- playerState("gone", "/pic/404")
	waitUntil(t, "track without cover", func() bool { return title(s) == "gone" })
	if d := time.Since(start); d > coverHold/2 {
		t.Errorf("a missing cover held the track for %v", d)
	}
	for len(asked) > 0 {
		<-asked
	}
	for range 5 { // a failed picture isn't tried again
		if shown(s) != nil {
			t.Fatal("old cover on a new track")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(asked) != 0 {
		t.Error("fetched a failed cover again")
	}

	start = time.Now()
	events <- playerState("slow", "/pic/slow")
	waitUntil(t, "track with a slow cover", func() bool { return title(s) == "slow" })
	if d := time.Since(start); d < coverHold/2 {
		t.Errorf("didn't wait for the cover (%v)", d)
	}
}

func TestPicturePath(t *testing.T) {
	for _, tc := range []struct{ local, picture, want string }{
		{"", "/api/a", "/api/a"},
		{"/api/local", "https://cdn.example/a.jpg", "/api/local"},
		{"", "https://cdn.example/a.jpg", ""},
		{"", "//cdn.example/a.jpg", ""},
	} {
		e := Entity{Attributes: map[string]any{"entity_picture": tc.picture, "entity_picture_local": tc.local}}
		if got := picturePath(e); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

// The address of a picture holds an access token; it must not reach the log.
func TestCoverErrorHidesToken(t *testing.T) {
	c := &Client{URL: "http://127.0.0.1:1", Token: "t"}
	_, err := c.fetchCover(context.Background(), "/api/x?token=secret")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("got %v", err)
	}
}

func TestDecodeCoverTransparent(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 20, 10)))
	g, err := DecodeCover(b.Bytes())
	if err != nil || g.Bounds().Dx() != 20 || g.GrayAt(5, 5) != (color.Gray{255}) {
		t.Errorf("transparent isn't white: %v", err)
	}
	if _, err := DecodeCover([]byte("no picture")); err == nil {
		t.Error("decoded garbage")
	}
}
