package media

import (
	"image"
	"math"
	"sort"
	"strings"
)

// ColourTags describes a picture by its colours and light: sunset, night,
// dark, sky, water, greenery, black-and-white, bright. It needs no
// model and is cheap, so it runs on every preview; it can't recognise
// things (a dog, a cake) – that is what the optional local vision model is
// for.
func ColourTags(img image.Image) []string {
	small := ResizeTo(img, 48, 36)
	w, h := 48, 36
	type px struct{ h, s, v float64 }
	ps := make([]px, 0, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := small.PixOffset(x, y)
			r, g, b := float64(small.Pix[i])/255, float64(small.Pix[i+1])/255, float64(small.Pix[i+2])/255
			hh, ss, vv := hsv(r, g, b)
			ps = append(ps, px{hh, ss, vv})
		}
	}
	share := func(y0, y1 int, ok func(p px) bool) float64 {
		n, c := 0, 0
		for y := y0; y < y1; y++ {
			for x := 0; x < w; x++ {
				n++
				if ok(ps[y*w+x]) {
					c++
				}
			}
		}
		if n == 0 {
			return 0
		}
		return float64(c) / float64(n)
	}
	var meanS, meanV float64
	for _, p := range ps {
		meanS += p.s
		meanV += p.v
	}
	meanS /= float64(len(ps))
	meanV /= float64(len(ps))
	var tags []string
	add := func(t ...string) { tags = append(tags, t...) }

	if meanS < 0.07 {
		add("black-and-white")
	}
	lights := share(0, h, func(p px) bool { return p.v > 0.6 }) // lamps and windows, softened by shrinking
	switch {
	case meanV < 0.16 && lights > 0.005:
		add("night")
	case meanV < 0.2:
		add("dark")
	case meanV > 0.78 && meanS < 0.25:
		add("bright")
	}
	// Logos, icons and screenshots are made of a few flat colours; scene
	// words (sunset, sky, water, greenery) would be wrong for them.
	counts := map[[3]uint8]int{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := small.PixOffset(x, y)
			counts[[3]uint8{small.Pix[i] >> 4, small.Pix[i+1] >> 4, small.Pix[i+2] >> 4}]++
		}
	}
	top := make([]int, 0, len(counts))
	for _, n := range counts {
		top = append(top, n)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(top)))
	flat := 0
	for i := 0; i < len(top) && i < 3; i++ {
		flat += top[i]
	}
	if float64(flat) > 0.85*float64(w*h) {
		return append(tags, "graphic")
	}
	warm := func(p px) bool { return (p.h < 50 || p.h > 330) && p.s > 0.35 && p.v > 0.3 }
	if meanV >= 0.16 && share(0, h/2, warm) > 0.3 && share(0, h, warm) > 0.25 {
		add("sunset")
	}
	blueSky := func(p px) bool { return p.h >= 185 && p.h <= 250 && p.s > 0.18 && p.v > 0.45 }
	if share(0, h/3, blueSky) > 0.45 {
		add("sky")
	}
	water := func(p px) bool { return p.h >= 165 && p.h <= 235 && p.s > 0.25 && p.v > 0.2 }
	if share(h/2, h, water) > 0.4 {
		add("water")
	}
	// Snow is left to the vision model: by colour alone it can't be told
	// from pale, flat backgrounds (screenshots, product shots).
	green := func(p px) bool { return p.h >= 65 && p.h <= 170 && p.s > 0.25 && p.v > 0.15 }
	if share(0, h, green) > 0.35 {
		add("greenery", "nature")
	}
	return tags
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func hsv(r, g, b float64) (float64, float64, float64) {
	max := math.Max(r, math.Max(g, b))
	min := math.Min(r, math.Min(g, b))
	v := max
	if max == 0 {
		return 0, 0, 0
	}
	s := (max - min) / max
	if max == min {
		return 0, s, v
	}
	var h float64
	switch max {
	case r:
		h = (g - b) / (max - min)
	case g:
		h = 2 + (b-r)/(max-min)
	default:
		h = 4 + (r-g)/(max-min)
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h, s, v
}

// colourWords are the tags ColourTags can give; re-tagging replaces them.
var colourWords = map[string]bool{"black-and-white": true, "night": true, "dark": true, "bright": true, "sunset": true,
	"sky": true, "water": true, "greenery": true, "nature": true, "graphic": true, "snow": true, "winter": true}

// WithoutColourTags drops the colour-and-light tags from a tag list, keeping
// words from other sources (a vision model).
func WithoutColourTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if !colourWords[t] {
			out = append(out, t)
		}
	}
	return out
}

// MergeTags joins tag lists into one sorted, de-duplicated, space-separated
// string, as stored in the catalog.
func MergeTags(lists ...[]string) string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, t := range l {
			t = strings.ToLower(strings.TrimSpace(t))
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}
