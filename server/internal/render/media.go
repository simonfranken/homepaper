package render

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"strings"

	"homepaper/internal/ha"
)

// The media player widget (D-024). It shows what is playing and how long the
// track is, never how far it has played: Home Assistant reports position and
// volume changes all the time, and anything drawn from them would refresh the
// panel. As drawn, only play/pause and a new track change pixels.

func init() {
	register(&Kind{
		Name: "media", Label: "Media player", Description: "What's playing: title, artist and length. Updates on play, pause and a new track.",
		MinW: 2, MinH: 1, DefaultW: 4, DefaultH: 2,
		Fields: []Field{
			{Key: "entity", Label: "Media player", Type: FieldEntity, Domains: []string{"media_player"}, Required: true},
			{Key: "label", Label: "Label", Type: FieldText, Placeholder: "Entity name",
				Help: "While something plays, shown from two rows tall."},
			{Key: "cover", Label: "Show the cover", Type: FieldBool, Default: true,
				Help: "In black and white dots, from about 3 cells wide and 2 rows tall."},
		},
		render: renderMedia,
	})
}

// media is what the widget shows of a media_player entity.
type media struct {
	playing bool   // else paused
	title   string // never empty while something is playing or paused
	by      string // artist, series or channel
	album   string
	length  string // "3:45", or "" when unknown (radio, live streams)
	idle    string // set when nothing plays: the words to show instead
}

func mediaOf(e ha.Entity) media {
	first := func(not string, keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(e.Attr(k)); v != "" && v != not {
				return v
			}
		}
		return ""
	}
	m := media{}
	switch e.State {
	case "playing", "buffering":
		// Buffering comes and goes between tracks; it isn't worth a refresh.
		m.playing = true
	case "paused":
	case "off":
		return media{idle: "Off"}
	case "standby":
		return media{idle: "Standby"}
	default: // idle, on
		return media{idle: "Nothing playing"}
	}
	m.title = first("", "media_title", "media_channel", "app_name", "source")
	if m.title == "" {
		m.title = m.word()
	}
	m.by = first(m.title, "media_artist", "media_album_artist", "media_series_title", "media_channel")
	m.album = first(m.title, "media_album_name")
	if m.album == m.by {
		m.album = ""
	}
	if d, ok := e.AttrFloat("media_duration"); ok {
		m.length = trackLength(d)
	}
	return m
}

func (m media) word() string {
	if m.playing {
		return "Playing"
	}
	return "Paused"
}

// trackLength formats seconds as "3:45" or "1:02:03". Live streams report
// zero or absurdly long durations, which give "".
func trackLength(sec float64) string {
	if !(sec >= 1 && sec < 24*3600) {
		return ""
	}
	s := int(math.Round(sec))
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func renderMedia(c *ctx, r R) {
	e, ok := c.entity("entity")
	label := c.str("label", e.Name())
	if !ok {
		c.missing(r, label)
		return
	}
	m := mediaOf(e)
	if m.idle != "" {
		// Calm: regular weight, no icon.
		r = c.label(r, label)
		px := fit(m.idle, fontRegular, []int{25, 20, 17}, r.W, r.H)
		c.T(ellip(m.idle, fontRegular, px, r.W), fontRegular, px, r.X, r.Y+(r.H+capH(face(fontRegular, px)))/2, 0)
		return
	}
	if r.H < 80 {
		c.mediaRow(r, m)
		return
	}
	if c.opts["cover"] != false {
		if img := c.states.Cover(e); img != nil {
			r = c.cover(r, img)
		}
	}

	r = c.label(r, label)
	const foot = 20
	c.mediaFoot(R{r.X, r.bottom() - foot, r.W, foot}, m)
	r.H -= foot + 10

	// Below the title: artist, then album when there's room for it.
	const gap = 10
	c17, c14 := capH(face(fontRegular, 17)), capH(face(fontRegular, 14))
	below := 0
	if m.by != "" {
		below = gap + c17
	}
	lines, px := titleLines(m.title, r.W, r.H-below)
	capT, lead := capH(face(fontBold, px)), titleLead(px)
	h := capT + (len(lines)-1)*lead + below
	album := m.album != "" && h+gap+c14 <= r.H
	if album {
		h += gap + c14
	}
	y := r.Y + max(r.H-h, 0)/2 + capT
	for i, l := range lines {
		c.T(l, fontBold, px, r.X, y+i*lead, 0)
	}
	y += (len(lines) - 1) * lead
	if m.by != "" {
		y += gap + c17
		c.T(ellip(m.by, fontRegular, 17, r.W), fontRegular, 17, r.X, y, 0)
	}
	if album {
		y += gap + c14
		c.T(ellip(m.album, fontRegular, 14, r.W), fontRegular, 14, r.X, y, 0)
	}
}

// cover draws the picture at the left of r and returns the space beside it.
// It keeps the picture's shape. Where it would leave too little room for the
// text or come out too small to recognise, it isn't drawn.
//
// The dots are black and white in grey mode too: a changed grey pixel would
// cost a full refresh with every track (D-018).
func (c *ctx) cover(r R, img *image.Gray) R {
	const gap, minText, minSide = 16, 168, 88
	b := img.Bounds()
	boxW, boxH := min(r.W-gap-minText, r.H), r.H
	w, h := boxW, boxW*b.Dy()/b.Dx()
	if h > boxH {
		w, h = boxH*b.Dx()/b.Dy(), boxH
	}
	if max(w, h) < minSide || min(w, h) < minSide/2 {
		return r
	}
	at := image.Rect(r.X, r.Y+(r.H-h)/2, r.X+w, r.Y+(r.H-h)/2+h)
	// A black edge, so light covers don't dissolve into the paper.
	c.fill(R{at.Min.X, at.Min.Y, w, h})
	in := at.Inset(1)
	draw.Draw(c.canvas(), in, dither(img, in.Dx(), in.Dy()), image.Point{}, draw.Src)
	return R{r.X + w + gap, r.Y, r.W - w - gap, r.H}
}

// mediaRow is the one-row layout: icon, title over artist, and the length
// from three cells wide. The player's name is dropped.
func (c *ctx) mediaRow(r R, m media) {
	c.playPause(float64(r.X+11), float64(r.Y+r.H/2), 24, m.playing)
	x, right := r.X+34, r.right()
	if m.length != "" && r.W >= 200 {
		f := face(fontRegular, 17)
		right -= c.T(m.length, fontRegular, 17, right, r.Y+(r.H+capH(f))/2, 1) + 12
	}
	w := right - x
	px := fit(m.title, fontBold, []int{25, 20, 17}, w, r.H)
	h := capH(face(fontBold, px))
	c14 := capH(face(fontRegular, 14))
	if m.by != "" {
		h += 10 + c14
	}
	y := r.Y + (r.H-h)/2 + capH(face(fontBold, px))
	c.T(ellip(m.title, fontBold, px, w), fontBold, px, x, y, 0)
	if m.by != "" {
		c.T(ellip(m.by, fontRegular, 14, w), fontRegular, 14, x, y+10+c14, 0)
	}
}

// mediaFoot is the bottom line: play or pause, then the track as a plain bar
// with its length at the end. The bar has no fill, so it doesn't claim a
// position. Without a known length the state is spelled out instead.
func (c *ctx) mediaFoot(r R, m media) {
	cy := r.Y + r.H/2
	c.playPause(float64(r.X+9), float64(cy), 20, m.playing)
	x := r.X + 28
	f := face(fontRegular, 17)
	base := cy + capH(f)/2
	if m.length == "" {
		c.T(m.word(), fontRegular, 17, x, base, 0)
		return
	}
	end := r.right() - c.T(m.length, fontRegular, 17, r.right(), base, 1) - 12
	c.hline(x, end, cy-1, 3)
	c.vline(x, cy-5, cy+6, 2)
	c.vline(end-2, cy-5, cy+6, 2)
}

// titleLead is the distance between two title baselines.
func titleLead(px int) int { return px * 6 / 5 }

// titleLines picks the largest size at which the whole title fits w x h on
// one line, else on two smaller ones; a title too long for that is shortened.
func titleLines(s string, w, h int) ([]string, int) {
	for _, px := range []int{44, 34, 25} {
		if f := face(fontBold, px); capH(f) <= h && width(f, s) <= w {
			return []string{s}, px
		}
	}
	for _, px := range []int{25, 20} {
		f := face(fontBold, px)
		if width(f, s) <= w {
			return []string{s}, px
		}
		if capH(f)+titleLead(px) <= h {
			if a, b := splitLine(s, px, w); a != "" && width(f, b) <= w {
				return []string{a, b}, px
			}
		}
	}
	const px = 20
	if capH(face(fontBold, px))+titleLead(px) <= h {
		if a, b := splitLine(s, px, w); a != "" {
			return []string{a, ellip(b, fontBold, px, w)}, px
		}
	}
	return []string{ellip(s, fontBold, px, w)}, px
}

// splitLine breaks s after the last word that fits w. The first part is
// empty when not even one word fits, or when everything does.
func splitLine(s string, px, w int) (string, string) {
	words := strings.Fields(s)
	for n := len(words) - 1; n > 0; n-- {
		if a := strings.Join(words[:n], " "); width(face(fontBold, px), a) <= w {
			return a, strings.Join(words[n:], " ")
		}
	}
	return "", s
}

// playPause shows the state, not the action: a triangle while playing, two
// bars while paused.
func (c *ctx) playPause(cx, cy, s float64, playing bool) {
	c.setInk()
	if playing {
		c.dc.MoveTo(cx-s*0.32, cy-s*0.42)
		c.dc.LineTo(cx+s*0.42, cy)
		c.dc.LineTo(cx-s*0.32, cy+s*0.42)
		c.dc.ClosePath()
	} else {
		c.dc.DrawRectangle(math.Round(cx-s*0.32), math.Round(cy-s*0.4), math.Round(s*0.22), math.Round(s*0.8))
		c.dc.DrawRectangle(math.Round(cx+s*0.1), math.Round(cy-s*0.4), math.Round(s*0.22), math.Round(s*0.8))
	}
	c.dc.Fill()
}
