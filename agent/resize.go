// 盒式缩放（票 54，spec 决策 61）：两趟盒平均——先按目标行累加源行的预乘
// RGBA，再在列窗口上平均并合成到白底。CPU O(源像素 + 目标像素)，只缩不放；
// 预乘公式 R = (ΣR' + (255·N − ΣA)) / N（R' = R·A/255 的预乘值），透明像素
// 视为白底，输出恒不透明（JPEG 无 alpha 通道）。
package main

import (
	"image"
)

// resizeBox 把 src 缩到 dw×dh（盒平均 + 白底合成）。目标尺寸非法或源为空
// 时返回 nil。只缩不放：dw/dh 大于源尺寸时按 1:1 窗口复制（调用方不会这
// 么用——缩放只在长边超限时发生）。
func resizeBox(src image.Image, dw, dh int) *image.RGBA {
	if src == nil || dw <= 0 || dh <= 0 {
		return nil
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// 列累加缓冲：当前目标行的源行窗口内，逐列的预乘 RGBA 与 alpha 合计
	// （uint64 防溢出：8000px 宽 × 每通道 ≤255·N，N ≤ 72MiB 行高不现实，
	// 实际 ≤1600 行也远够）。
	acc := make([]uint64, sw*4)
	for dy := 0; dy < dh; dy++ {
		y0 := b.Min.Y + dy*sh/dh
		y1 := b.Min.Y + (dy+1)*sh/dh
		if y1 <= y0 {
			y1 = y0 + 1 // 只缩不放的兜底：窗口至少 1 行
		}
		if y1 > b.Max.Y {
			y1 = b.Max.Y
		}
		clear(acc)
		for y := y0; y < y1; y++ {
			for x := 0; x < sw; x++ {
				r, g, bl, a := src.At(b.Min.X+x, y).RGBA()
				// RGBA() 返回的已是 16 位预乘值（票 54 审查：再乘一次 alpha
				// 是双重预乘，半透明像素会偏暗）——右移折回 8 位预乘域直用。
				acc[x*4+0] += uint64(r >> 8)
				acc[x*4+1] += uint64(g >> 8)
				acc[x*4+2] += uint64(bl >> 8)
				acc[x*4+3] += uint64(a >> 8)
			}
		}
		rows := y1 - y0
		for dx := 0; dx < dw; dx++ {
			x0 := b.Min.X + dx*sw/dw
			x1 := b.Min.X + (dx+1)*sw/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > b.Max.X {
				x1 = b.Max.X
			}
			var sumR, sumG, sumB, sumA uint64
			for x := x0 - b.Min.X; x < x1-b.Min.X; x++ {
				i := x * 4
				sumR += acc[i+0]
				sumG += acc[i+1]
				sumB += acc[i+2]
				sumA += acc[i+3]
			}
			n := uint64(rows * (x1 - x0))
			if n == 0 {
				continue
			}
			// 合成到白底：R = (ΣR' + (255·N − ΣA)) / N。
			out := [3]uint64{
				(sumR + 255*n - sumA) / n,
				(sumG + 255*n - sumA) / n,
				(sumB + 255*n - sumA) / n,
			}
			for c := range out {
				if out[c] > 255 {
					out[c] = 255
				}
			}
			i := dst.PixOffset(dx, dy)
			dst.Pix[i+0] = uint8(out[0])
			dst.Pix[i+1] = uint8(out[1])
			dst.Pix[i+2] = uint8(out[2])
			dst.Pix[i+3] = 255
		}
	}
	return dst
}
