package main

import (
	"image"
	"image/color"
	"os"
	"path/filepath"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"golang.org/x/image/draw"
)

// サムネイル（縮小して持つ。一覧で多数を表示しても、毎回読み直さない）と、クリックで原寸を出すポップアップ

const thumbPx = 420 // 縮小の長辺（高 DPI でも粗く見えない大きさ）

func (a *App) loadThumb(path string) *imgEntry {
	if a.thumbs == nil {
		a.thumbs = map[string]*imgEntry{}
	}
	if e, ok := a.thumbs[path]; ok && entryFresh(e, path) {
		e.used = a.frameNo
		return e
	}
	e := &imgEntry{used: a.frameNo}
	stampEntry(e, path)
	a.thumbs[path] = e
	evictOldest(a.thumbs, maxThumbs)
	if err := checkImageSize(path); err != nil {
		e.msg = err.Error()
		return e
	}
	f, err := os.Open(path)
	if err != nil {
		return e
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return e
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return e
	}
	tw, th := w, h
	if w > thumbPx || h > thumbPx {
		if w >= h {
			tw, th = thumbPx, h*thumbPx/w
		} else {
			tw, th = w*thumbPx/h, thumbPx
		}
	}
	if th < 1 {
		th = 1
	}
	if tw < 1 {
		tw = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	e.op = paint.NewImageOp(dst)
	e.w, e.h = tw, th
	e.ok = true
	return e
}

// thumbW: 大きめのサムネイル。クリックすると、原寸のポップアップを出す
func (a *App) thumbW(path string, wDp, hDp int) layout.Widget {
	return func(gtx C) D {
		c := a.click("thumb." + path)
		for c.Clicked(gtx) {
			a.popup = path
		}
		return c.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Point{}
			gtx.Constraints.Max = image.Pt(gtx.Dp(unit.Dp(float32(wDp))), gtx.Dp(unit.Dp(float32(hDp))))
			e := a.loadThumb(path)
			if !e.ok {
				return D{}
			}
			// 縮小した画像を、枠いっぱいまで拡大して表示する（元の大きさを超えない）
			s := float32(gtx.Constraints.Max.X) / float32(e.w)
			if sh := float32(gtx.Constraints.Max.Y) / float32(e.h); sh < s {
				s = sh
			}
			d := widgetImage(gtx, e, s)
			pointer.CursorPointer.Add(gtx.Ops)
			return d
		})
	}
}

// popupLayer: 原寸の画像を、画面の上に重ねて出す（どこかをクリックすると閉じる）
func (a *App) popupLayer(gtx C) D {
	if a.popup == "" {
		return D{}
	}
	size := gtx.Constraints.Max
	c := a.click("popup.close")
	for c.Clicked(gtx) {
		a.popup = ""
		return D{}
	}
	return c.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, color.NRGBA{A: 0xD8}, clip.Rect{Max: size}.Op())
		e := a.loadImage(a.popup)
		gtx.Constraints = layout.Exact(size)
		layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				return layout.UniformInset(unit.Dp(16)).Layout(gtx, func(gtx C) D {
					return layout.Center.Layout(gtx, func(gtx C) D {
						if !e.ok {
							return trBody2(a.th, Tf("画像を開けません: %s", filepath.Base(a.popup))).Layout(gtx)
						}
						return fitImage(gtx, e, 1) // 原寸（画面に入らないときだけ縮める）
					})
				})
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
					return layout.Center.Layout(gtx, func(gtx C) D {
						l := trBody2(a.th, Tf("%s（%d×%d）  クリックで閉じる", filepath.Base(a.popup), e.w, e.h))
						l.Color = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
						return l.Layout(gtx)
					})
				})
			}),
		)
		return D{Size: size}
	})
}

func widgetImage(gtx C, e *imgEntry, s float32) D {
	return widget.Image{Src: e.op, Fit: widget.Unscaled, Scale: s / gtx.Metric.PxPerDp}.Layout(gtx)
}
