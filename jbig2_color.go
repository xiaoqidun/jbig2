// Copyright 2026-2027 肖其顿 (XIAO QI DUN)
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package jbig2

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
)

// colorRunBytes 估算单个颜色游程条目占用的内存字节数
const colorRunBytes uint64 = 16

// defaultColorPalette 默认调色板
var defaultColorPalette = func() []color.NRGBA64 {
	values := [...]uint32{
		0x000000, 0x808080, 0xc0c0c0, 0xffffff,
		0xff0000, 0x00ff00, 0x0000ff, 0xffff00,
		0x00ffff, 0xff00ff, 0x800000, 0x008000,
		0x000080, 0x808000, 0x008080, 0x800080,
		0xffa500, 0xcccc00, 0x990000, 0x00cc00,
		0x009900, 0xcccc00, 0x999900, 0x660000,
		0x0000cc, 0x000099, 0xcc00cc, 0x990099,
		0x00cccc, 0x009999, 0x666666, 0x999999,
	}
	palette := make([]color.NRGBA64, len(values))
	for i, value := range values {
		palette[i] = color.NRGBA64{uint16(value>>16) * 257, uint16((value>>8)&255) * 257, uint16(value&255) * 257, 65535}
	}
	return palette
}()

// colorRun 颜色游程
type colorRun struct {
	length uint32
	value  color.NRGBA64
}

// newColorImage 创建彩色图像
// 入参: width 宽度, height 高度
// 返回: *image.NRGBA64 图像
func newColorImage(width, height int32) *image.NRGBA64 {
	if width <= 0 || height <= 0 || uint64(width)*uint64(height) > uint64(math.MaxInt)/8 {
		return nil
	}
	return image.NewNRGBA64(image.Rect(0, 0, int(width), int(height)))
}

// newZeroHeightColorImage 创建初始高度为零的彩色占位图像
// 入参: width 宽度
// 返回: *image.NRGBA64 图像
func newZeroHeightColorImage(width int32) *image.NRGBA64 {
	if width <= 0 {
		return nil
	}
	return image.NewNRGBA64(image.Rect(0, 0, int(width), 0))
}

// expandColorImage 按几何倍增容量扩展彩色页面高度，避免条带模式反复整图拷贝
// 入参: img 原彩色图像, width 目标宽度, height 目标高度, maxCapBytes 允许预分配容量上限，为0时不限
// 返回: *image.NRGBA64 扩展后的彩色图像
func expandColorImage(img *image.NRGBA64, width, height int32, maxCapBytes uint64) *image.NRGBA64 {
	if width <= 0 || height <= 0 || uint64(width)*uint64(height) > uint64(math.MaxInt)/8 {
		return nil
	}
	stride := int(width) * 8
	newLen := int(height) * stride
	if img != nil && img.Rect.Min.X == 0 && img.Rect.Min.Y == 0 && img.Rect.Dx() == int(width) && img.Stride == stride {
		if newLen <= cap(img.Pix) {
			if newLen > len(img.Pix) {
				clear(img.Pix[len(img.Pix):newLen])
			}
			img.Pix = img.Pix[:newLen]
			img.Rect.Max.Y = int(height)
			return img
		}
		newCap := newLen
		if cap(img.Pix) > 0 && cap(img.Pix) <= math.MaxInt/2 {
			if doubled := cap(img.Pix) * 2; doubled > newCap {
				newCap = doubled
			}
		}
		if maxCapBytes > 0 && uint64(newCap) > maxCapBytes {
			if uint64(newLen) <= maxCapBytes {
				newCap = int(maxCapBytes)
			} else {
				newCap = newLen
			}
		}
		if newCap < newLen {
			newCap = newLen
		}
		pix := make([]byte, newLen, newCap)
		copy(pix, img.Pix)
		img.Pix = pix
		img.Rect.Max.Y = int(height)
		return img
	}
	grown := newColorImage(width, height)
	if grown != nil && img != nil {
		draw.Draw(grown, img.Bounds(), img, image.Point{}, draw.Src)
	}
	return grown
}

// readColorComponent 读取颜色分量
// 入参: stream 位流, length 分量字节数
// 返回: uint16 分量值, error 错误信息
func readColorComponent(stream *BitStream, length byte) (uint16, error) {
	switch length {
	case 1:
		value, err := stream.Read1Byte()
		return uint16(value) * 257, err
	case 2:
		return stream.ReadShortInteger()
	case 4:
		value, err := stream.ReadInteger()
		return uint16((uint64(value)*65535 + 2147483647) / 4294967295), err
	}
	return 0, errors.New("unsupported color component length")
}

// decodeColorRuns 在上下文与内存预算约束内解码文本颜色游程
// 入参: ctx 上下文, budget 内存预算, stream 位流, count 实例数, palette 调色板, directRGB 是否允许直接RGB
// 返回: []colorRun 颜色游程, bool 是否直接RGB, uint64 已预留内存字节数, error 错误信息
func decodeColorRuns(ctx context.Context, budget *decodeBudget, stream *BitStream, count uint32, palette []color.NRGBA64, directRGB bool) ([]colorRun, bool, uint64, error) {
	if err := checkContext(ctx); err != nil {
		return nil, false, 0, err
	}
	components, err := stream.Read1Byte()
	if err != nil || (components != 1 && !(directRGB && components == 3)) {
		return nil, false, 0, errors.New("unsupported text color components")
	}
	length, err := stream.Read1Byte()
	if err != nil || length != 1 {
		return nil, false, 0, errors.New("unsupported text color component length")
	}
	values, err := stream.ReadInteger()
	if err != nil || values != count {
		return nil, false, 0, errors.New("text color count mismatch")
	}
	var runs []colorRun
	var reserved uint64
	releaseOnErr := func(e error) ([]colorRun, bool, uint64, error) {
		budget.releaseMemory(reserved)
		return nil, false, 0, e
	}
	for remaining := count; remaining > 0; {
		if len(runs)&63 == 0 {
			if err := checkContext(ctx); err != nil {
				return releaseOnErr(err)
			}
		}
		shortRun, err := stream.Read1Byte()
		if err != nil {
			return releaseOnErr(err)
		}
		run := uint32(shortRun)
		if run == 0 {
			longRun, err := stream.ReadShortInteger()
			if err != nil {
				return releaseOnErr(err)
			}
			run = uint32(longRun)
		}
		if run == 0 || run > remaining {
			return releaseOnErr(errors.New("invalid text color run"))
		}
		var value color.NRGBA64
		if components == 1 {
			id, err := stream.Read1Byte()
			if err != nil || int(id) >= len(palette) {
				return releaseOnErr(errors.New("text color index out of bounds"))
			}
			value = palette[id]
		} else {
			r, errR := readColorComponent(stream, 1)
			g, errG := readColorComponent(stream, 1)
			b, errB := readColorComponent(stream, 1)
			if errR != nil || errG != nil || errB != nil {
				return releaseOnErr(errors.New("truncated text color"))
			}
			value = color.NRGBA64{r, g, b, 65535}
		}
		if budget != nil {
			nextLen := uint64(len(runs)) + 1
			if len(runs) == cap(runs) && cap(runs) > 0 {
				nextCap := max(nextLen, uint64(cap(runs))*2)
				growPeak := (uint64(cap(runs)) + nextCap) * colorRunBytes
				if growPeak > reserved {
					if err := budget.checkAddMemory(growPeak - reserved); err != nil {
						need := nextLen * colorRunBytes
						if need > reserved {
							if err := budget.reserveMemory(need - reserved); err != nil {
								return releaseOnErr(err)
							}
							reserved = need
						}
						grown := make([]colorRun, len(runs), int(nextLen))
						copy(grown, runs)
						runs = grown
					}
				}
			}
			need := nextLen * colorRunBytes
			if need > reserved {
				if err := budget.reserveMemory(need - reserved); err != nil {
					return releaseOnErr(err)
				}
				reserved = need
			}
		}
		runs = append(runs, colorRun{run, value})
		remaining -= run
	}
	if stream.GetByteLeft() != 0 {
		return releaseOnErr(errors.New("unexpected text color data"))
	}
	return runs, components == 3, reserved, nil
}

// paintColorMask 绘制彩色前景
// 入参: dst 目标图像, mask 前景掩码, x 横坐标, y 纵坐标, value 颜色
func paintColorMask(dst *image.NRGBA64, mask *Image, x, y int32, value color.NRGBA64) {
	left := max(int64(0), int64(x))
	top := max(int64(0), int64(y))
	right := min(int64(dst.Rect.Dx()), int64(x)+int64(mask.width))
	bottom := min(int64(dst.Rect.Dy()), int64(y)+int64(mask.height))
	for py := top; py < bottom; py++ {
		for px := left; px < right; px++ {
			if mask.GetPixel(int32(px-int64(x)), int32(py-int64(y))) != 0 {
				dst.SetNRGBA64(int(px), int(py), value)
			}
		}
	}
}

// composeMonochromeColor 按区域组合方式将黑白位图绘制到彩色页面
// 入参: dst 目标图像, mask 区域掩码, ri 区域信息
func composeMonochromeColor(dst *image.NRGBA64, mask *Image, ri *RegionInfo) {
	left := max(int64(0), int64(ri.X))
	top := max(int64(0), int64(ri.Y))
	right := min(int64(dst.Rect.Dx()), int64(ri.X)+int64(mask.width))
	bottom := min(int64(dst.Rect.Dy()), int64(ri.Y)+int64(mask.height))
	op := composeOpFromRegionFlags(ri.Flags)
	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			value := dst.NRGBA64At(int(x), int(y))
			foreground := mask.GetPixel(int32(x-int64(ri.X)), int32(y-int64(ri.Y))) != 0
			switch op {
			case ComposeOr:
				if foreground {
					value = color.NRGBA64{A: 65535}
				}
			case ComposeAnd:
				if !foreground {
					value = color.NRGBA64{}
				}
			case ComposeXor, ComposeXnor:
				if foreground == (op == ComposeXor) {
					if value.A == 0 {
						value = color.NRGBA64{A: 65535}
					} else {
						value = color.NRGBA64{}
					}
				}
			case ComposeReplace:
				value = color.NRGBA64{}
				if foreground {
					value.A = 65535
				}
			}
			dst.SetNRGBA64(int(x), int(y), value)
		}
	}
}

// parseColorPalette 解析调色板段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseColorPalette(segment *Segment) Result {
	flags, err := d.stream.Read1Byte()
	if err != nil || (flags>>1)&15 > 1 {
		return ResultFailure
	}
	for flags&1 != 0 {
		flags, err = d.stream.Read1Byte()
		if err != nil || flags&0xfe != 0 {
			return ResultFailure
		}
	}
	components, err := d.stream.Read1Byte()
	if err != nil || components != 3 {
		return ResultFailure
	}
	length, err := d.stream.Read1Byte()
	if err != nil || (length != 1 && length != 2 && length != 4) {
		return ResultFailure
	}
	count, err := d.stream.ReadInteger()
	if err != nil || uint64(count)*3*uint64(length) > uint64(d.stream.GetByteLeft()) {
		return ResultFailure
	}
	if err := d.budget.checkAddMemory(uint64(count) * 8); err != nil {
		return d.fail(err)
	}
	palette := make([]color.NRGBA64, count)
	for i := range palette {
		if i&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return d.fail(err)
			}
		}
		r, errR := readColorComponent(d.stream, length)
		g, errG := readColorComponent(d.stream, length)
		b, errB := readColorComponent(d.stream, length)
		if errR != nil || errG != nil || errB != nil {
			return ResultFailure
		}
		palette[i] = color.NRGBA64{r, g, b, 65535}
	}
	segment.ColorPalette = palette
	segment.ResultType = JBig2ColorPalettePointer
	return ResultSuccess
}

// getColorPalette 获取区域调色板
// 入参: segment 段
// 返回: []color.NRGBA64 颜色集合, error 错误信息
func (d *Document) getColorPalette(segment *Segment) ([]color.NRGBA64, error) {
	total := uint64(len(defaultColorPalette))
	hasExtra := false
	for idx, number := range segment.ReferredToSegmentNumbers {
		if idx&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return nil, err
			}
		}
		ref := d.FindSegmentByNumber(number)
		if ref == nil {
			return nil, errors.New("color palette reference not found")
		}
		if ref.Flags.Type == 54 && len(ref.ColorPalette) > 0 {
			hasExtra = true
			add := uint64(len(ref.ColorPalette))
			if add > uint64(math.MaxInt)/8-total {
				limit := uint64(math.MaxInt)
				if d.budget != nil {
					limit = min(limit, d.budget.limits.MaxMemoryBytes)
				}
				return nil, &LimitError{Resource: "memory", Limit: limit, Required: math.MaxUint64}
			}
			total += add
		}
	}
	if !hasExtra {
		return defaultColorPalette, nil
	}
	if err := d.budget.checkAddMemory(total * 8); err != nil {
		return nil, err
	}
	palette := make([]color.NRGBA64, 0, int(total))
	palette = append(palette, defaultColorPalette...)
	for idx, number := range segment.ReferredToSegmentNumbers {
		if idx&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return nil, err
			}
		}
		ref := d.FindSegmentByNumber(number)
		if ref != nil && ref.Flags.Type == 54 && len(ref.ColorPalette) > 0 {
			palette = append(palette, ref.ColorPalette...)
		}
	}
	return palette, nil
}

// paintColorSymbol 按颜色游程为当前文本符号着色
// 入参: mask 实例掩码, x 横坐标, y 纵坐标
// 返回: error 错误信息
func (t *TRDProc) paintColorSymbol(mask *Image, x, y int32) error {
	if len(t.colorRuns) == 0 {
		return errors.New("too many colored symbol instances")
	}
	paintColorMask(t.colorImage, mask, x, y, t.colorRuns[0].value)
	t.colorRuns[0].length--
	if t.colorRuns[0].length == 0 {
		t.colorRuns = t.colorRuns[1:]
	}
	return nil
}

// composeColorRegion 将区域解码结果合成到彩色页面
// 入参: segment 段, ri 区域信息
// 返回: Result 组合结果
func (d *Document) composeColorRegion(segment *Segment, ri *RegionInfo) Result {
	if d.colorPage.Rect.Dy() != int(d.page.Height()) {
		if d.page.Height() > 0 {
			if err := d.resizePageMemory(d.page.Width(), d.page.Height(), true); err != nil {
				return d.fail(err)
			}
			var maxCap uint64
			if d.budget != nil {
				maxCap = d.budget.limits.MaxMemoryBytes
			}
			grown := expandColorImage(d.colorPage, d.page.Width(), d.page.Height(), maxCap)
			if grown == nil {
				return ResultFailure
			}
			d.colorPage = grown
		}
	}
	if segment.colorImage != nil {
		point := image.Pt(int(ri.X), int(ri.Y))
		draw.Draw(d.colorPage, segment.colorImage.Bounds().Add(point), segment.colorImage, image.Point{}, draw.Over)
	} else if !d.referenceColors {
		composeMonochromeColor(d.colorPage, segment.Image, ri)
	}
	return ResultSuccess
}

// finalizeColorPage 补齐参考色彩页面的透明背景并返回彩色图像
// 返回: *image.NRGBA64 彩色页面图像
func (d *Document) finalizeColorPage() *image.NRGBA64 {
	if d.referenceColors {
		for y := 0; y < d.colorPage.Rect.Dy(); y++ {
			for x := 0; x < d.colorPage.Rect.Dx(); x++ {
				if d.colorPage.NRGBA64At(x, y).A == 0 {
					d.colorPage.SetNRGBA64(x, y, color.NRGBA64{65535, 65535, 65535, 65535})
				}
			}
		}
	}
	return d.colorPage
}

// pageImage 获取页面图像
// 返回: image.Image 页面图像
func (d *Document) pageImage() image.Image {
	if d.colorPage != nil {
		return d.finalizeColorPage()
	}
	return d.page.ToGoImage()
}

// pageNativeImage 获取页面原生图像，黑白页面返回1位打包*Image，彩色页面返回*image.NRGBA64
// 返回: image.Image 页面图像
func (d *Document) pageNativeImage() image.Image {
	if d.colorPage != nil {
		return d.finalizeColorPage()
	}
	return d.page
}
