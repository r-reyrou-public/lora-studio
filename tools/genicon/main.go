//go:build ignore

// アイコン（assets/icon.ico と assets/icon.png）を作る。
// 使い方: go run tools/genicon/main.go
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

const S = 1024 // 描画の解像度（縮小して、各サイズを作る）

type rgba = color.NRGBA

func mix(a, b rgba, t float64) rgba {
	t = math.Max(0, math.Min(1, t))
	return rgba{uint8(float64(a.R)*(1-t) + float64(b.R)*t), uint8(float64(a.G)*(1-t) + float64(b.G)*t), uint8(float64(a.B)*(1-t) + float64(b.B)*t), 255}
}

func inEllipse(x, y, cx, cy, rx, ry float64) bool {
	dx, dy := (x-cx)/rx, (y-cy)/ry
	return dx*dx+dy*dy <= 1
}

func inRoundRect(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || x > x1 || y < y0 || y > y1 {
		return false
	}
	cx := math.Max(x0+r, math.Min(x, x1-r))
	cy := math.Max(y0+r, math.Min(y, y1-r))
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

// 4 つの先がある星（きらめき）
func inSparkle(x, y, cx, cy, r float64) bool {
	dx, dy := math.Abs(x-cx)/r, math.Abs(y-cy)/r
	return math.Sqrt(dx)+math.Sqrt(dy) <= 1
}

func render() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, S, S))
	navyTop, navyBot := rgba{0x1b, 0x2a, 0x5c, 255}, rgba{0x0c, 0x12, 0x2e, 255}
	hair := rgba{0x0d, 0x0e, 0x18, 255}
	hairSheen := rgba{0x2c, 0x3a, 0x6e, 255}
	skin := rgba{0xfb, 0xe3, 0xd3, 255}
	skinShade := rgba{0xf0, 0xc9, 0xb8, 255}
	for py := 0; py < S; py++ {
		for px := 0; px < S; px++ {
			x, y := float64(px)+0.5, float64(py)+0.5
			if !inRoundRect(x, y, 24, 24, S-24, S-24, 210) {
				continue
			}
			c := mix(navyTop, navyBot, y/S)
			// 背景の淡い光
			if inEllipse(x, y, 512, 470, 430, 430) {
				c = mix(c, rgba{0x3a, 0x55, 0xa8, 255}, 0.28*(1-math.Hypot(x-512, y-470)/430))
			}
			// 長い黒髪（うしろ側）
			if inRoundRect(x, y, 215, 250, 809, 905, 190) || inEllipse(x, y, 512, 470, 300, 330) {
				c = mix(hair, hairSheen, 0.5*math.Max(0, 1-math.Hypot(x-400, y-330)/260))
			}
			// 顔
			if inEllipse(x, y, 512, 560, 178, 214) {
				c = mix(skin, skinShade, math.Max(0, (y-640)/220))
			}
			// ぱっつん前髪（まっすぐ切りそろえた前髪）
			if inEllipse(x, y, 512, 470, 232, 258) && y < 488 {
				c = mix(hair, hairSheen, 0.45*math.Max(0, 1-math.Hypot(x-420, y-300)/220))
			}
			// 顔の横の髪
			if (x > 318 && x < 362 || x > 662 && x < 706) && y > 470 && y < 800 && inEllipse(x, y, 512, 600, 270, 330) {
				c = hair
			}
			// 青い瞳
			for _, ex := range []float64{446, 578} {
				if inEllipse(x, y, ex, 612, 42, 58) {
					c = mix(rgba{0x5d, 0xa2, 0xff, 255}, rgba{0x16, 0x3a, 0xa8, 255}, (y-554)/116)
				}
				if inEllipse(x, y, ex-12, 590, 12, 17) {
					c = rgba{255, 255, 255, 255}
				}
			}
			// 小さな口
			if inEllipse(x, y, 512, 700, 20, 7) && y > 700 {
				c = rgba{0xd9, 0x7a, 0x86, 255}
			}
			// きらめき
			if inSparkle(x, y, 800, 245, 118) {
				c = mix(rgba{0xff, 0xff, 0xff, 255}, rgba{0x9e, 0xd8, 0xff, 255}, (y-130)/230)
			}
			if inSparkle(x, y, 255, 800, 52) {
				c = rgba{0xbf, 0xe4, 0xff, 255}
			}
			img.SetNRGBA(px, py, rgba{c.R, c.G, c.B, 255})
		}
	}
	// 角丸の外側を、透明にする（上の描画で、塗っていない部分は、初期値の透明のまま）
	return img
}

// 箱形の平均で縮小（きれいに縮める）
func scale(src *image.NRGBA, n int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, n, n))
	f := float64(S) / float64(n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var r, g, b, a, w float64
			for sy := int(float64(y) * f); sy < int(float64(y+1)*f); sy++ {
				for sx := int(float64(x) * f); sx < int(float64(x+1)*f); sx++ {
					c := src.NRGBAAt(sx, sy)
					al := float64(c.A)
					r += float64(c.R) * al
					g += float64(c.G) * al
					b += float64(c.B) * al
					a += al
					w++
				}
			}
			if a > 0 {
				dst.SetNRGBA(x, y, rgba{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / w)})
			}
		}
	}
	return dst
}

func main() {
	big := render()
	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	var pngs [][]byte
	for _, n := range sizes {
		var buf bytes.Buffer
		if err := png.Encode(&buf, scale(big, n)); err != nil {
			panic(err)
		}
		pngs = append(pngs, buf.Bytes())
	}
	os.MkdirAll("assets", 0o755)
	// ICO（PNG 圧縮の画像を並べる）
	var ico bytes.Buffer
	binary.Write(&ico, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	off := 6 + 16*len(sizes)
	for i, n := range sizes {
		w := byte(n)
		if n >= 256 {
			w = 0
		}
		ico.Write([]byte{w, w, 0, 0})
		binary.Write(&ico, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&ico, binary.LittleEndian, uint32(len(pngs[i])))
		binary.Write(&ico, binary.LittleEndian, uint32(off))
		off += len(pngs[i])
	}
	for _, p := range pngs {
		ico.Write(p)
	}
	if err := os.WriteFile(filepath.Join("assets", "icon.ico"), ico.Bytes(), 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join("assets", "icon.png"), pngs[len(pngs)-1], 0o644); err != nil {
		panic(err)
	}
	println("assets/icon.ico, assets/icon.png")
}
