package ha

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Covers of media players (D-024). The renderer asks Store.Cover for the
// picture of the state it draws; only players asked for recently are fetched.
// When such a player reports a new picture, the client holds its new state
// back until the picture is there, so title and cover reach the panel in one
// refresh.

const (
	// coverHold is how long a new state waits for its cover at most.
	coverHold = 2 * time.Second
	// coverTimeout is when a download is given up.
	coverTimeout = 15 * time.Second
	// coverWanted is how long after a render a player's covers are still
	// fetched. Displays render at least once a minute.
	coverWanted = 5 * time.Minute

	coverMaxBytes  = 16 << 20
	coverMaxPixels = 40_000_000
	// CoverSize is the longest side of a stored cover.
	CoverSize = 480
)

// cover is a fetched picture and the path it came from. A nil image means
// that path had no usable picture, so it isn't tried again.
type cover struct {
	path string
	img  *image.Gray
}

// picturePath is where Home Assistant itself serves the entity's picture, or
// "" without one. entity_picture may point to another host; HA then offers
// its own copy as entity_picture_local. Other hosts are never contacted.
func picturePath(e Entity) string {
	for _, k := range []string{"entity_picture_local", "entity_picture"} {
		if p, _ := e.Attributes[k].(string); strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
			return p
		}
	}
	return ""
}

// Cover returns the picture belonging to exactly this state of a media
// player, or nil while there is none. Asking also requests it: listeners are
// told once it has been fetched.
func (s *Store) Cover(e Entity) *image.Gray {
	path := picturePath(e)
	if path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.coverAsked[e.ID] = time.Now()
	if c, ok := s.covers[e.ID]; ok && c.path == path {
		return c.img
	}
	select {
	case s.coverMissing <- struct{}{}:
	default:
	}
	return nil
}

// setCover stores a fetched picture without telling listeners.
func (s *Store) setCover(id, path string, img *image.Gray) {
	s.mu.Lock()
	s.covers[id] = cover{path, img}
	s.mu.Unlock()
}

// hasCover reports whether path was already fetched, successfully or not.
func (s *Store) hasCover(id, path string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.covers[id]
	return ok && c.path == path
}

// wantsCover reports whether a widget showing the player's cover was drawn
// recently.
func (s *Store) wantsCover(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.coverAsked[id]
	return ok && time.Since(t) < coverWanted
}

// missingCovers lists the players whose cover is wanted but not fetched.
func (s *Store) missingCovers() []Entity {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Entity
	for id, t := range s.coverAsked {
		e, ok := s.entities[id]
		if !ok || time.Since(t) >= coverWanted {
			continue
		}
		if p := picturePath(e); p != "" && s.covers[id].path != p {
			out = append(out, e)
		}
	}
	return out
}

type coverResult struct {
	id, path string
	img      *image.Gray
	err      error
}

type heldState struct {
	entity Entity
	until  time.Time
}

// coverLoader fetches covers for one Home Assistant session. Its methods run
// on the session's goroutine; only downloads run beside it.
type coverLoader struct {
	c       *Client
	ctx     context.Context
	results chan coverResult
	loading map[string]string // entity → path being fetched
	held    map[string]heldState
	timer   *time.Timer // fires when the next held state is due
}

func newCoverLoader(ctx context.Context, c *Client) *coverLoader {
	t := time.NewTimer(time.Hour)
	t.Stop()
	return &coverLoader{c: c, ctx: ctx, results: make(chan coverResult),
		loading: map[string]string{}, held: map[string]heldState{}, timer: t}
}

// hold takes a changed state and reports whether it keeps it back to wait
// for the cover. If not, the caller stores the state now.
func (l *coverLoader) hold(id string, e *Entity) bool {
	prev, waiting := l.held[id]
	delete(l.held, id)
	if e == nil || !strings.HasPrefix(id, "media_player.") {
		return false
	}
	path := picturePath(*e)
	if path == "" || !l.c.Store.wantsCover(id) || l.c.Store.hasCover(id, path) {
		return false
	}
	if cur, ok := l.c.Store.Get(id); ok && picturePath(cur) == path {
		// The state on display already goes without this cover.
		l.fetch(id, path)
		return false
	}
	// Changes that follow each other share the first one's deadline, so a
	// player that keeps changing its picture is not held back forever.
	until := time.Now().Add(coverHold)
	if waiting {
		until = prev.until
	}
	l.held[id] = heldState{*e, until}
	l.fetch(id, path)
	l.schedule()
	return true
}

func (l *coverLoader) schedule() {
	var next time.Time
	for _, h := range l.held {
		if next.IsZero() || h.until.Before(next) {
			next = h.until
		}
	}
	if next.IsZero() {
		l.timer.Stop()
	} else {
		l.timer.Reset(time.Until(next))
	}
}

// release stores the held states that have waited long enough.
func (l *coverLoader) release() {
	now := time.Now()
	for id, h := range l.held {
		if !h.until.After(now) {
			delete(l.held, id)
			l.c.Store.Set(id, &h.entity)
		}
	}
	l.schedule()
}

// fetchMissing starts the downloads the renderer asked for.
func (l *coverLoader) fetchMissing() {
	for _, e := range l.c.Store.missingCovers() {
		if _, held := l.held[e.ID]; !held {
			l.fetch(e.ID, picturePath(e))
		}
	}
}

func (l *coverLoader) fetch(id, path string) {
	if l.loading[id] == path {
		return
	}
	l.loading[id] = path
	go func() {
		img, err := l.c.fetchCover(l.ctx, path)
		select {
		case l.results <- coverResult{id, path, img, err}:
		case <-l.ctx.Done():
		}
	}()
}

// done takes a finished download and releases the state waiting for it.
func (l *coverLoader) done(r coverResult) {
	if l.loading[r.id] != r.path {
		return // the player has moved on to another picture
	}
	delete(l.loading, r.id)
	if r.err != nil {
		l.c.Log.Info("no cover", "entity", r.id, "err", r.err)
	}
	l.c.Store.setCover(r.id, r.path, r.img)
	if h, ok := l.held[r.id]; ok && picturePath(h.entity) == r.path {
		delete(l.held, r.id)
		l.schedule()
		l.c.Store.Set(r.id, &h.entity)
	} else if r.img != nil {
		l.c.Store.notify([]string{r.id})
	}
}

// coverHTTP doesn't follow redirects: covers come from Home Assistant only.
var coverHTTP = &http.Client{Timeout: coverTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

// fetchCover downloads a picture from Home Assistant. The path carries an
// access token, so errors must not repeat it.
func (c *Client) fetchCover(ctx context.Context, path string) (*image.Gray, error) {
	base := strings.TrimSuffix(strings.TrimRight(c.URL, "/"), "/api/websocket")
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, errors.New("invalid picture address")
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res, err := coverHTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Home Assistant answered %s", res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, coverMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > coverMaxBytes {
		return nil, errors.New("the picture is too large")
	}
	return DecodeCover(data)
}

// DecodeCover turns a picture into greyscale, at most CoverSize on its
// longest side.
func DecodeCover(data []byte) (*image.Gray, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > coverMaxPixels/cfg.Height {
		return nil, fmt.Errorf("unusable picture size %d x %d", cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if m := max(w, h); m > CoverSize {
		w, h = max(w*CoverSize/m, 1), max(h*CoverSize/m, 1)
	}
	// On white, for pictures with transparency.
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	stddraw.Draw(rgba, rgba.Bounds(), image.NewUniform(color.White), image.Point{}, stddraw.Src)
	draw.CatmullRom.Scale(rgba, rgba.Bounds(), src, b, draw.Over, nil)
	g := image.NewGray(rgba.Bounds())
	stddraw.Draw(g, g.Bounds(), rgba, image.Point{}, stddraw.Src)
	return g, nil
}
