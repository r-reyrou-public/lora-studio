package main

import (
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"sort"
)

// 画像の測定結果（瞳の左右差・暗さ、髪の周辺の別色）
type Measure struct {
	EyesFound    bool
	OddEye       bool
	DarkEye      bool
	InnerSuspect bool
	InnerFrac    float64
	Note         string
}

func rgb2hsv(r, g, b float64) (h, s, v float64) {
	mx := math.Max(r, math.Max(g, b))
	mn := math.Min(r, math.Min(g, b))
	v = mx
	d := mx - mn
	if mx > 0 {
		s = d / mx
	}
	if d == 0 {
		return 0, s, v
	}
	switch mx {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return
}

func hueDiff(a, b float64) float64 {
	d := math.Abs(a - b)
	if d > 180 {
		d = 360 - d
	}
	return d
}

type hsvImg struct {
	w, h    int
	H, S, V []float32
}

func loadHSV(path string, maxW int) (*hsvImg, error) {
	if err := checkImageSize(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	im, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := im.Bounds()
	step := 1
	if b.Dx() > maxW {
		step = b.Dx() / maxW
		if step < 1 {
			step = 1
		}
	}
	w, h := b.Dx()/step, b.Dy()/step
	o := &hsvImg{w: w, h: h, H: make([]float32, w*h), S: make([]float32, w*h), V: make([]float32, w*h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(im.At(b.Min.X+x*step, b.Min.Y+y*step)).(color.NRGBA)
			hh, ss, vv := rgb2hsv(float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
			i := y*w + x
			o.H[i], o.S[i], o.V[i] = float32(hh), float32(ss), float32(vv)
		}
	}
	return o, nil
}

type blob struct {
	area           int
	x0, y0, x1, y1 int
	cx, cy         float64
	h, s, v        float64
	pix            []int
}

func components(mask []bool, w, h int) []blob {
	seen := make([]bool, len(mask))
	var out []blob
	stack := make([]int, 0, 256)
	for i := range mask {
		if !mask[i] || seen[i] {
			continue
		}
		b := blob{x0: w, y0: h}
		stack = append(stack[:0], i)
		seen[i] = true
		for len(stack) > 0 {
			k := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := k%w, k/w
			b.area++
			b.pix = append(b.pix, k)
			b.cx += float64(x)
			b.cy += float64(y)
			if x < b.x0 {
				b.x0 = x
			}
			if x > b.x1 {
				b.x1 = x
			}
			if y < b.y0 {
				b.y0 = y
			}
			if y > b.y1 {
				b.y1 = y
			}
			for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				if nx < 0 || ny < 0 || nx >= w || ny >= h {
					continue
				}
				nk := ny*w + nx
				if mask[nk] && !seen[nk] {
					seen[nk] = true
					stack = append(stack, nk)
				}
			}
		}
		b.cx /= float64(b.area)
		b.cy /= float64(b.area)
		out = append(out, b)
	}
	return out
}

// 瞳の色相(eyeHue)に近い画素の塊を探し、左右ペアを見つけて比べる。
// 見つからない（目を閉じている・横向き・色が違う）ときは判定しない（EyesFound=false）。
func Analyze(path string, p *Project, tags map[string]float64) (*Measure, error) {
	img, err := loadHSV(path, 512)
	if err != nil {
		return nil, err
	}
	m := &Measure{}
	th := p.Thresholds
	w, h := img.w, img.h
	mask := make([]bool, w*h)
	eyeCand := make([]bool, w*h)
	// 顔検出の枠（タガーの補助スクリプトが出す。見つからなければ、瞳の測定はしない）
	fx, fy, fw, fh := tags["face:x"], tags["face:y"], tags["face:w"], tags["face:h"]
	hasFace := fw > 0 && fh > 0
	var faceX0, faceX1, faceY0, faceY1 int
	if hasFace {
		faceX0, faceX1 = int(fx*float64(w)), int((fx+fw)*float64(w))
		faceY0, faceY1 = int((fy+0.22*fh)*float64(h)), int((fy+0.72*fh)*float64(h))
	}
	if p.EyeHue > 0 && hasFace {
		for y := faceY0; y < faceY1 && y < h; y++ {
			for x := faceX0; x < faceX1 && x < w; x++ {
				i := y*w + x
				if img.S[i] > 0.35 && img.V[i] > 0.25 && hueDiff(float64(img.H[i]), p.EyeHue) < 30 {
					mask[i] = true
				}
			}
		}
	}
	minArea := int(fw * fh * float64(w*h) * 0.0015)
	if minArea < 8 {
		minArea = 8
	}
	var bl []blob
	for _, b := range components(mask, w, h) {
		if b.area >= minArea {
			// 虹彩の色は、塊のうち明るい半分の画素で測る（縁の暗い画素・まつげの影を除く）
			vs := make([]float64, 0, b.area)
			for _, k := range b.pix {
				vs = append(vs, float64(img.V[k]))
			}
			sort.Float64s(vs)
			med := vs[len(vs)/2]
			var sx, sy, ss, sv float64
			n := 0.0
			for _, k := range b.pix {
				if float64(img.V[k]) < med {
					continue
				}
				a := float64(img.H[k]) * math.Pi / 180
				sx += math.Cos(a)
				sy += math.Sin(a)
				ss += float64(img.S[k])
				sv += float64(img.V[k])
				n++
			}
			hh := math.Atan2(sy, sx) * 180 / math.Pi
			if hh < 0 {
				hh += 360
			}
			b.h, b.s, b.v = hh, ss/n, sv/n
			bl = append(bl, b)
		}
	}
	sort.Slice(bl, func(i, j int) bool { return bl[i].area > bl[j].area })
	var pair [2]*blob
	if hasFace {
		cx := (fx + fw/2) * float64(w)
		var L, R *blob
		for i := range bl {
			b := &bl[i]
			if b.cx < cx && (L == nil || b.area > L.area) {
				L = b
			}
			if b.cx >= cx && (R == nil || b.area > R.area) {
				R = b
			}
		}
		if L != nil && R != nil && math.Abs(L.cy-R.cy) < fh*float64(h)*0.25 {
			pair = [2]*blob{L, R}
		}
	}
	if pair[0] != nil {
		m.EyesFound = true
		a, b := pair[0], pair[1]
		bh := float64(a.y1-a.y0+1+b.y1-b.y0+1) / 2
		for bi := range bl {
			bb := &bl[bi]
			if bb == a || bb == b || math.Abs(bb.cy-(a.cy+b.cy)/2) < 2*bh {
				for _, k := range bb.pix {
					eyeCand[k] = true
				}
			}
		}
		dh := hueDiff(a.h, b.h)
		ds := math.Abs(a.s - b.s)
		dv := math.Abs(a.v - b.v)
		ratio := float64(a.y1-a.y0+1) / float64(b.y1-b.y0+1)
		if ratio < 1 {
			ratio = 1 / ratio
		}
		avg := (a.v + b.v) / 2
		mn := math.Min(a.v, b.v)
		m.Note = Tf("色相差%.0f° 彩度差%.2f 明るさ差%.2f 大きさ比%.1f 明るさ%.2f/%.2f", dh, ds, dv, ratio, a.v, b.v)
		if dh >= th.EyeHueDiff || ds >= th.EyeSatDiff || dv >= th.EyeValDiff {
			m.OddEye = true
		}
		if (th.EyeDarkOne > 0 && mn < th.EyeDarkOne) || (th.EyeDarkAvg > 0 && avg < th.EyeDarkAvg) {
			m.DarkEye = true
		}
		if ratio > th.EyeSizeRatio {
			m.OddEye = true
		}
	}
	// 髪の周辺の別色（黒髪が前提。それ以外の髪色のときは、タグ判定だけにする）
	if p.HairHue == "black" || p.HairHue == "" {
		dark := make([]float32, w*h) // 積分画像
		iw := w + 1
		integ := make([]float32, (w+1)*(h+1))
		for y := 0; y < h; y++ {
			row := float32(0)
			for x := 0; x < w; x++ {
				if img.V[y*w+x] < 0.28 {
					row++
				}
				integ[(y+1)*iw+x+1] = integ[y*iw+x+1] + row
			}
		}
		_ = dark
		cnt := 0
		const r = 4
		y1 := int(float64(h) * 0.40)
		for y := r; y < y1; y++ {
			for x := r; x < w-r; x++ {
				i := y*w + x
				if eyeCand[i] || img.S[i] < 0.45 || img.V[i] < 0.30 {
					continue
				}
				hh := float64(img.H[i])
				if hh < 55 || hh > 345 { // 肌・橙〜赤は除く（赤は髪飾り・服が多い）
					continue
				}
				a := integ[(y+r+1)*iw+x+r+1] - integ[(y-r)*iw+x+r+1] - integ[(y+r+1)*iw+x-r] + integ[(y-r)*iw+x-r]
				if a/float32((2*r+1)*(2*r+1)) >= 0.35 {
					cnt++
				}
			}
		}
		m.InnerFrac = float64(cnt) / float64(w*h)
		m.InnerSuspect = m.InnerFrac >= th.InnerFrac
	}
	return m, nil
}
