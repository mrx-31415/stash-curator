// Covers for the Stash groups that mirror lanes (lanegroups.go), drawn here:
// the lane's colour, icon and name, and the mood's name, so groups of one lane
// with different moods can be told apart.
package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Noto Serif Bold (SIL Open Font License 1.1), cut down to Latin, Greek and
// Cyrillic.
//
//go:embed fonts/NotoSerif-Bold-subset.ttf
var coverFont []byte

const (
	coverWidth  = 600
	coverHeight = 900
	coverLeft   = 54
	coverText   = coverWidth - 2*coverLeft
)

var coverDark = color.RGBA{0x10, 0x17, 0x1b, 0xff}

// laneArt is each lane's colour and icon, as in plugin/stash-curator.css and
// .js. The icons are Font Awesome Free 5 (CC BY 4.0) outlines, 512 units high.
var laneArt = map[string]struct {
	color color.RGBA
	icon  string
}{
	"for_you":      {color.RGBA{0x61, 0x92, 0xd4, 0xff}, `M259.3 17.8L194 150.2 47.9 171.5c-26.2 3.8-36.7 36.1-17.7 54.6l105.7 103-25 145.5c-4.5 26.3 23.2 46 46.4 33.7L288 439.6l130.7 68.7c23.2 12.2 50.9-7.4 46.4-33.7l-25-145.5 105.7-103c19-18.5 8.5-50.8-17.7-54.6L382 150.2 316.7 17.8c-11.7-23.6-45.6-23.9-57.4 0z`},
	"best_bets":    {color.RGBA{0xe4, 0xa2, 0x41, 0xff}, `M248 8C111.03 8 0 119.03 0 256s111.03 248 248 248 248-111.03 248-248S384.97 8 248 8zm0 432c-101.69 0-184-82.29-184-184 0-101.69 82.29-184 184-184 101.69 0 184 82.29 184 184 0 101.69-82.29 184-184 184zm0-312c-70.69 0-128 57.31-128 128s57.31 128 128 128 128-57.31 128-128-57.31-128-128-128zm0 192c-35.29 0-64-28.71-64-64s28.71-64 64-64 64 28.71 64 64-28.71 64-64 64z`},
	"new_arrivals": {color.RGBA{0x94, 0xc0, 0x5e, 0xff}, `M567.938 243.908L462.25 85.374A48.003 48.003 0 0 0 422.311 64H153.689a48 48 0 0 0-39.938 21.374L8.062 243.908A47.994 47.994 0 0 0 0 270.533V400c0 26.51 21.49 48 48 48h480c26.51 0 48-21.49 48-48V270.533a47.994 47.994 0 0 0-8.062-26.625zM162.252 128h251.497l85.333 128H376l-32 64H232l-32-64H76.918l85.334-128z`},
	"revisit":      {color.RGBA{0xa9, 0x8b, 0xd6, 0xff}, `M504 255.531c.253 136.64-111.18 248.372-247.82 248.468-59.015.042-113.223-20.53-155.822-54.911-11.077-8.94-11.905-25.541-1.839-35.607l11.267-11.267c8.609-8.609 22.353-9.551 31.891-1.984C173.062 425.135 212.781 440 256 440c101.705 0 184-82.311 184-184 0-101.705-82.311-184-184-184-48.814 0-93.149 18.969-126.068 49.932l50.754 50.754c10.08 10.08 2.941 27.314-11.313 27.314H24c-8.837 0-16-7.163-16-16V38.627c0-14.254 17.234-21.393 27.314-11.314l49.372 49.372C129.209 34.136 189.552 8 256 8c136.81 0 247.747 110.78 248 247.531zm-180.912 78.784l9.823-12.63c8.138-10.463 6.253-25.542-4.21-33.679L288 256.349V152c0-13.255-10.745-24-24-24h-16c-13.255 0-24 10.745-24 24v135.651l65.409 50.874c10.463 8.137 25.541 6.253 33.679-4.21z`},
	"stretch":      {color.RGBA{0x60, 0xc3, 0xa0, 0xff}, `M448 344v112a23.94 23.94 0 0 1-24 24H312c-21.39 0-32.09-25.9-17-41l36.2-36.2L224 295.6 116.77 402.9 153 439c15.09 15.1 4.39 41-17 41H24a23.94 23.94 0 0 1-24-24V344c0-21.4 25.89-32.1 41-17l36.19 36.2L184.46 256 77.18 148.7 41 185c-15.1 15.1-41 4.4-41-17V56a23.94 23.94 0 0 1 24-24h112c21.39 0 32.09 25.9 17 41l-36.2 36.2L224 216.4l107.23-107.3L295 73c-15.09-15.1-4.39-41 17-41h112a23.94 23.94 0 0 1 24 24v112c0 21.4-25.89 32.1-41 17l-36.19-36.2L263.54 256l107.28 107.3L407 327.1c15.1-15.2 41-4.5 41 16.9z`},
	"blind_spots":  {color.RGBA{0xda, 0x8b, 0x5f, 0xff}, `M320 400c-75.85 0-137.25-58.71-142.9-133.11L72.2 185.82c-13.79 17.3-26.48 35.59-36.72 55.59a32.35 32.35 0 0 0 0 29.19C89.71 376.41 197.07 448 320 448c26.91 0 52.87-4 77.89-10.46L346 397.39a144.13 144.13 0 0 1-26 2.61zm313.82 58.1l-110.55-85.44a331.25 331.25 0 0 0 81.25-102.07 32.35 32.35 0 0 0 0-29.19C550.29 135.59 442.93 64 320 64a308.15 308.15 0 0 0-147.32 37.7L45.46 3.37A16 16 0 0 0 23 6.18L3.37 31.45A16 16 0 0 0 6.18 53.9l588.36 454.73a16 16 0 0 0 22.46-2.81l19.64-25.27a16 16 0 0 0-2.82-22.45zm-183.72-142l-39.3-30.38A94.75 94.75 0 0 0 416 256a94.76 94.76 0 0 0-121.31-92.21A47.65 47.65 0 0 1 304 192a46.64 46.64 0 0 1-1.54 10l-73.61-56.89A142.31 142.31 0 0 1 320 112a143.92 143.92 0 0 1 144 144c0 21.63-5.29 41.79-13.9 60.11z`},
	"dormant":      {color.RGBA{0x82, 0x8c, 0xce, 0xff}, `M176 256c44.11 0 80-35.89 80-80s-35.89-80-80-80-80 35.89-80 80 35.89 80 80 80zm352-128H304c-8.84 0-16 7.16-16 16v144H64V80c0-8.84-7.16-16-16-16H16C7.16 64 0 71.16 0 80v352c0 8.84 7.16 16 16 16h32c8.84 0 16-7.16 16-16v-48h512v48c0 8.84 7.16 16 16 16h32c8.84 0 16-7.16 16-16V240c0-61.86-50.14-112-112-112z`},
}

// laneCover draws a group's cover as a JPEG.
func laneCover(lane, mood string) ([]byte, error) {
	art, ok := laneArt[lane]
	if !ok {
		return nil, fmt.Errorf("unknown lane: %s", lane)
	}
	family, err := opentype.Parse(coverFont)
	if err != nil {
		return nil, err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, coverWidth, coverHeight))
	for y := range coverHeight {
		for x := range coverWidth {
			// From the lane's colour at the top left to dark at the bottom.
			at := math.Min(1, (float64(x)*0.34+float64(y)*0.94)/820)
			canvas.SetRGBA(x, y, mixColor(art.color, coverDark, 0.38+0.62*at))
		}
	}
	// The same icon twice: large and faint behind, small and white in front.
	if err := drawIcon(canvas, art.icon, 260, -60, 620.0/512, color.RGBA{18, 18, 18, 18}); err != nil {
		return nil, err
	}
	if err := drawIcon(canvas, art.icon, coverLeft, 400, 150.0/512, color.RGBA{255, 255, 255, 255}); err != nil {
		return nil, err
	}
	for y := coverHeight - 14; y < coverHeight; y++ {
		for x := range coverWidth {
			canvas.SetRGBA(x, y, art.color)
		}
	}
	drawer := font.Drawer{Dst: canvas, Src: image.White}
	if drawer.Face, err = opentype.NewFace(family, &opentype.FaceOptions{Size: 92, DPI: 72}); err != nil {
		return nil, err
	}
	baseline := 676
	for _, line := range wrapWords(drawer, laneLabels[lane]) {
		drawer.Dot = fixed.P(coverLeft, baseline)
		drawer.DrawString(line)
		baseline += 94
	}
	if err := drawMoodName(drawer, family, mood); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func mixColor(from, to color.RGBA, share float64) color.RGBA {
	mix := func(a, b uint8) uint8 { return uint8(math.Round(float64(a)*(1-share) + float64(b)*share)) }
	return color.RGBA{mix(from.R, to.R), mix(from.G, to.G), mix(from.B, to.B), 0xff}
}

func wrapWords(drawer font.Drawer, text string) []string {
	var lines []string
	for _, word := range strings.Fields(text) {
		if last := len(lines) - 1; last >= 0 && drawer.MeasureString(lines[last]+" "+word) <= fixed.I(coverText) {
			lines[last] += " " + word
		} else {
			lines = append(lines, word)
		}
	}
	return lines
}

func drawMoodName(drawer font.Drawer, family *sfnt.Font, mood string) error {
	// Characters the font lacks (emoji, say) are left out.
	var buffer sfnt.Buffer
	text := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if index, err := family.GlyphIndex(&buffer, r); err != nil || index == 0 {
			return -1
		}
		return r
	}, mood)), " ")
	if text == "" {
		return nil
	}
	// A long name gets smaller letters, then is cut short.
	fits := func(value string) bool { return drawer.MeasureString(value) <= fixed.I(coverText) }
	var err error
	for size := 60.0; size >= 40; size -= 4 {
		if drawer.Face, err = opentype.NewFace(family, &opentype.FaceOptions{Size: size, DPI: 72}); err != nil {
			return err
		}
		if fits(text) {
			break
		}
	}
	if !fits(text) {
		letters := []rune(text)
		for len(letters) > 0 && !fits(strings.TrimSpace(string(letters))+"…") {
			letters = letters[:len(letters)-1]
		}
		text = strings.TrimSpace(string(letters)) + "…"
	}
	drawer.Src = image.NewUniform(color.RGBA{0xe6, 0xeb, 0xee, 0xff})
	drawer.Dot = fixed.P(coverLeft, 848)
	drawer.DrawString(text)
	return nil
}

var pathToken = regexp.MustCompile(`[A-Za-z]|-?(?:\d+\.?\d*|\.\d+)`)

// pathArguments is how many numbers each SVG path command takes.
var pathArguments = map[byte]int{'m': 2, 'l': 2, 'h': 1, 'v': 1, 'c': 6, 's': 4, 'a': 7, 'z': 0}

// drawIcon fills an SVG path at (left, top). It knows the commands Font
// Awesome uses, with circular arcs only.
func drawIcon(canvas *image.RGBA, path string, left, top, scale float64, fill color.RGBA) error {
	raster := vector.NewRasterizer(coverWidth, coverHeight)
	point := func(x, y float64) (float32, float32) { return float32(left + x*scale), float32(top + y*scale) }
	lineTo := func(x, y float64) { px, py := point(x, y); raster.LineTo(px, py) }
	tokens := pathToken.FindAllString(path, -1)
	var command byte
	var x, y, startX, startY, controlX, controlY float64
	for i := 0; i < len(tokens); {
		if letter := tokens[i][0]; letter >= 'A' {
			command = letter
			i++
		}
		kind := command | 0x20
		count, known := pathArguments[kind]
		if !known || i+count > len(tokens) {
			return fmt.Errorf("unsupported icon path command %q", command)
		}
		var n [7]float64
		for j := range count {
			value, err := strconv.ParseFloat(tokens[i+j], 64)
			if err != nil {
				return err
			}
			n[j] = value
		}
		i += count
		baseX, baseY := 0.0, 0.0
		if command == kind {
			baseX, baseY = x, y
		}
		curved := false
		switch kind {
		case 'm':
			x, y = baseX+n[0], baseY+n[1]
			startX, startY = x, y
			px, py := point(x, y)
			raster.MoveTo(px, py)
			// Further pairs after a move are lines.
			command-- // m to l, M to L
		case 'l':
			x, y = baseX+n[0], baseY+n[1]
			lineTo(x, y)
		case 'h':
			x = baseX + n[0]
			lineTo(x, y)
		case 'v':
			y = baseY + n[0]
			lineTo(x, y)
		case 'c', 's':
			firstX, firstY, rest := baseX+n[0], baseY+n[1], n[2:6]
			if kind == 's' {
				firstX, firstY, rest = 2*x-controlX, 2*y-controlY, n[0:4]
			}
			controlX, controlY = baseX+rest[0], baseY+rest[1]
			x, y = baseX+rest[2], baseY+rest[3]
			ax, ay := point(firstX, firstY)
			bx, by := point(controlX, controlY)
			cx, cy := point(x, y)
			raster.CubeTo(ax, ay, bx, by, cx, cy)
			curved = true
		case 'a':
			toX, toY := baseX+n[5], baseY+n[6]
			drawArc(x, y, toX, toY, n[0], n[3] != 0, n[4] != 0, lineTo)
			x, y = toX, toY
		case 'z':
			raster.ClosePath()
			x, y = startX, startY
		}
		if !curved {
			controlX, controlY = x, y
		}
	}
	raster.Draw(canvas, canvas.Bounds(), image.NewUniform(fill), image.Point{})
	return nil
}

// drawArc follows a circular arc in short lines.
func drawArc(x, y, toX, toY, radius float64, large, sweep bool, lineTo func(x, y float64)) {
	half := math.Hypot(toX-x, toY-y) / 2
	if half == 0 {
		return
	}
	radius = math.Max(radius, half)
	offset := math.Sqrt(radius*radius-half*half) / (2 * half)
	if large == sweep {
		offset = -offset
	}
	centerX, centerY := (x+toX)/2-offset*(toY-y), (y+toY)/2+offset*(toX-x)
	from := math.Atan2(y-centerY, x-centerX)
	turn := math.Atan2(toY-centerY, toX-centerX) - from
	if sweep && turn < 0 {
		turn += 2 * math.Pi
	} else if !sweep && turn > 0 {
		turn -= 2 * math.Pi
	}
	const steps = 16
	for i := 1; i <= steps; i++ {
		angle := from + turn*float64(i)/steps
		lineTo(centerX+radius*math.Cos(angle), centerY+radius*math.Sin(angle))
	}
}

// coverLaneGroup gives the group its cover when it has none, and a new one
// when its mood was renamed while the cover was still Curator's. One the user
// chose stays. Stash marks its placeholder with default=true.
func coverLaneGroup(base string, headers map[string]string, groupID string, group, previous laneGroup) error {
	data, err := graphqlQuery(base, headers, laneGroupCoverQuery, jvObj(jvKey("id", jvStr(groupID))))
	if err != nil {
		return err
	}
	if path := data.get("findGroup").get("front_image_path").asString(); path != "" && !strings.Contains(path, "default=true") {
		if previous.groupID != groupID || previous.name == group.name {
			return nil
		}
		current, err := fetchGroupCover(base, headers, path)
		if err != nil {
			return err
		}
		old, err := laneCover(previous.lane, previous.moodName())
		if err != nil {
			return err
		}
		if !bytes.Equal(current, old) {
			return nil
		}
	}
	cover, err := laneCover(group.lane, group.moodName())
	if err != nil {
		return err
	}
	_, err = graphqlQuery(base, headers, updateLaneGroupQuery, jvObj(jvKey("input", jvObj(
		jvKey("id", jvStr(groupID)),
		jvKey("front_image", jvStr("data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(cover)))))))
	return err
}

// fetchGroupCover reads a cover from Stash at the address Curator uses, which
// may differ from the host in the path Stash reports.
func fetchGroupCover(base string, headers map[string]string, path string) ([]byte, error) {
	at := strings.Index(path, "/group/")
	if at < 0 {
		return nil, fmt.Errorf("unexpected cover address")
	}
	request, err := http.NewRequest(http.MethodGet, base+path[at:], nil)
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	client := http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover request failed (HTTP %d)", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 20<<20))
}
