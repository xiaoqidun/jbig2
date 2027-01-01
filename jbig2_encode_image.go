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
	"encoding/binary"
	"fmt"
	"image"
	"reflect"
)

// 编码时每页的默认像素数和输出字节数上限
const (
	defaultEncodeMaxPixels    = 64 << 20
	defaultEncodeMaxPageBytes = 128 << 20
)

// normalizeEncodeOptions 复制编码选项并应用默认限制
// 入参: opts 编码参数
// 返回: Options 生效参数
func normalizeEncodeOptions(opts *Options) Options {
	var result Options
	if opts != nil {
		result = *opts
	}
	if result.MaxPixels == 0 {
		result.MaxPixels = defaultEncodeMaxPixels
	}
	if result.MaxPageBytes == 0 {
		result.MaxPageBytes = defaultEncodeMaxPageBytes
	}
	result.MaxPageBytes = min(result.MaxPageBytes, uint64(^uint32(0))-1, uint64(^uint(0)>>1))
	return result
}

// encodeImageBounds 检查输入图像及像素上限
// 入参: src 图像, maxPixels 像素上限
// 返回: image.Rectangle 图像边界, error 错误信息
func encodeImageBounds(src image.Image, maxPixels uint64) (image.Rectangle, error) {
	if src == nil {
		return image.Rectangle{}, ErrInvalidImage
	}
	value := reflect.ValueOf(src)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return image.Rectangle{}, ErrInvalidImage
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if bounds.Empty() || w <= 0 || h <= 0 {
		return image.Rectangle{}, ErrInvalidImage
	}
	if w > JBig2MaxImageSize || h > JBig2MaxImageSize || uint64(w)*uint64(h) > maxPixels {
		return image.Rectangle{}, ErrLimitExceeded
	}
	return bounds, nil
}

// binarizeImageBounds 检查二值化输入图像尺寸与平台切片可寻址范围
// 入参: src 图像
// 返回: image.Rectangle 图像边界, error 错误信息
func binarizeImageBounds(src image.Image) (image.Rectangle, error) {
	if src == nil {
		return image.Rectangle{}, ErrInvalidImage
	}
	value := reflect.ValueOf(src)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return image.Rectangle{}, ErrInvalidImage
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if bounds.Empty() || w <= 0 || h <= 0 {
		return image.Rectangle{}, ErrInvalidImage
	}
	if w > JBig2MaxImageSize || h > JBig2MaxImageSize {
		return image.Rectangle{}, ErrLimitExceeded
	}
	if _, _, ok := imageDataSize(int32(w), int32(h)); !ok {
		return image.Rectangle{}, ErrLimitExceeded
	}
	return bounds, nil
}

// packEncodeImage 获取只读二值位图
// 打包图像借用原数据，其他图像验证全部像素后转换，不修改输入
// 入参: ctx 取消上下文, src 图像, maxPixels 像素上限
// 返回: *Image 位图, bool 是否为内部池化分配, error 错误信息
func packEncodeImage(ctx context.Context, src image.Image, maxPixels uint64) (*Image, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	bounds, err := encodeImageBounds(src, maxPixels)
	if err != nil {
		return nil, false, err
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	w, h := bounds.Dx(), bounds.Dy()
	if packed, ok := src.(*Image); ok {
		if packed.stride < (packed.width-1)/8+1 || int64(packed.stride)*int64(packed.height) > int64(len(packed.data)) {
			return nil, false, ErrInvalidImage
		}
		return packed, false, nil
	}
	img := acquirePooledImageRaw(int32(w), int32(h))
	if img == nil {
		return nil, false, ErrInvalidImage
	}
	if gray, ok := src.(*image.Gray); ok {
		if !validPixelBuffer(len(gray.Pix), gray.Stride, w, h) {
			releasePooledImage(img)
			return nil, false, ErrInvalidImage
		}
		fullBytes := w >> 3
		for y := 0; y < h; y++ {
			if y&63 == 0 {
				if err := ctx.Err(); err != nil {
					releasePooledImage(img)
					return nil, false, err
				}
			}
			row := img.row(int32(y))
			pixels := gray.Pix[y*gray.Stride : y*gray.Stride+w]
			done := packGrayRowSIMD(row, pixels, fullBytes)
			x := done << 3
			for ; x <= w-8; x += 8 {
				value := binary.LittleEndian.Uint64(pixels[x:])
				if value&0x7f7f7f7f7f7f7f7f != ((value>>7)&0x0101010101010101)*127 {
					break
				}
				row[x>>3] = ^byte(((value & 0x0101010101010101) * 0x8040201008040201) >> 56)
			}
			if x < w {
				for byteIdx := x >> 3; x < w; byteIdx++ {
					var out byte
					for bit := uint(7); x < w; x++ {
						switch pixels[x] {
						case 0:
							out |= 1 << bit
						case 255:
						default:
							releasePooledImage(img)
							return nil, false, fmt.Errorf("%w at (%d, %d)", ErrNonBinaryImage, bounds.Min.X+x, bounds.Min.Y+y)
						}
						if bit == 0 {
							x++
							break
						}
						bit--
					}
					row[byteIdx] = out
				}
			}
		}
		if err := ctx.Err(); err != nil {
			releasePooledImage(img)
			return nil, false, err
		}
		return img, true, nil
	}
	var out *Image
	switch src := src.(type) {
	case *image.Gray16:
		out, err = packWidePixels(ctx, img, src.Pix, src.Stride, bounds, 2)
	case *image.RGBA64:
		out, err = packWidePixels(ctx, img, src.Pix, src.Stride, bounds, 8)
	case *image.NRGBA64:
		out, err = packWidePixels(ctx, img, src.Pix, src.Stride, bounds, 8)
	case *image.RGBA:
		out, err = packRGBAPixels(ctx, img, src.Pix, src.Stride, bounds)
	case *image.NRGBA:
		out, err = packRGBAPixels(ctx, img, src.Pix, src.Stride, bounds)
	case *image.Paletted:
		out, err = packPalettedPixels(ctx, img, src)
	default:
		native, _ := src.(image.RGBA64Image)
		for y := 0; y < h; y++ {
			if y&63 == 0 {
				if err := ctx.Err(); err != nil {
					releasePooledImage(img)
					return nil, false, err
				}
			}
			row := img.row(int32(y))
			for x := 0; x < w; {
				byteIdx := x >> 3
				var packed byte
				for bit := uint(7); x < w; x++ {
					var r, g, b, a uint32
					if native != nil {
						pixel := native.RGBA64At(bounds.Min.X+x, bounds.Min.Y+y)
						r, g, b, a = uint32(pixel.R), uint32(pixel.G), uint32(pixel.B), uint32(pixel.A)
					} else {
						r, g, b, a = src.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
					}
					if a != 0xffff || r != g || r != b || r != 0 && r != 0xffff {
						releasePooledImage(img)
						return nil, false, fmt.Errorf("%w at (%d, %d)", ErrNonBinaryImage, bounds.Min.X+x, bounds.Min.Y+y)
					}
					if r == 0 {
						packed |= 1 << bit
					}
					if bit == 0 {
						x++
						break
					}
					bit--
				}
				row[byteIdx] = packed
			}
		}
		if err := ctx.Err(); err != nil {
			releasePooledImage(img)
			return nil, false, err
		}
		return img, true, nil
	}
	if err != nil {
		releasePooledImage(img)
		return nil, false, err
	}
	return out, true, nil
}

// validPixelBuffer 检查像素缓冲是否容纳全部有效行
// 入参: length 缓冲长度, stride 行步长, rowBytes 每行有效字节数, height 行数
// 返回: bool 存储是否有效
func validPixelBuffer(length, stride, rowBytes, height int) bool {
	return stride >= rowBytes && length >= rowBytes && (height == 1 || stride <= (length-rowBytes)/(height-1))
}

// packRGBAPixels 验证并打包完全不透明的四通道黑白像素
// 入参: ctx 取消上下文, dst 目标位图, pixels 像素缓冲, stride 行步长, bounds 源图像边界
// 返回: *Image 黑白位图, error 错误信息
func packRGBAPixels(ctx context.Context, dst *Image, pixels []byte, stride int, bounds image.Rectangle) (*Image, error) {
	w, h := bounds.Dx(), bounds.Dy()
	if w > int(^uint(0)>>1)/4 || !validPixelBuffer(len(pixels), stride, w*4, h) {
		return nil, ErrInvalidImage
	}
	const alphaMask = 0xff000000ff000000
	const lsbMask = 0x0000000100000001
	fullBytes := w >> 3
	for y := 0; y < h; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		row := dst.row(int32(y))
		src := pixels[y*stride : y*stride+w*4]
		done := packRGBARowSIMD(row, src, fullBytes)
		x := done << 3
		for ; x <= w-8; x += 8 {
			s := src[x*4 : x*4+32]
			q0 := binary.LittleEndian.Uint64(s[0:8]) ^ alphaMask
			q1 := binary.LittleEndian.Uint64(s[8:16]) ^ alphaMask
			q2 := binary.LittleEndian.Uint64(s[16:24]) ^ alphaMask
			q3 := binary.LittleEndian.Uint64(s[24:32]) ^ alphaMask
			b0 := q0 & lsbMask
			b1 := q1 & lsbMask
			b2 := q2 & lsbMask
			b3 := q3 & lsbMask
			if (q0^b0*0x00ffffff)|(q1^b1*0x00ffffff)|(q2^b2*0x00ffffff)|(q3^b3*0x00ffffff) != 0 {
				break
			}
			packed := b0<<7 | b1<<5 | b2<<3 | b3<<1
			row[x>>3] = ^byte(packed | packed>>33)
		}
		if x < w {
			for byteIdx := x >> 3; x < w; byteIdx++ {
				var out byte
				for bit := uint(7); x < w; x++ {
					switch binary.LittleEndian.Uint32(src[x*4:]) {
					case 0xff000000:
						out |= 1 << bit
					case 0xffffffff:
					default:
						return nil, fmt.Errorf("%w at (%d, %d)", ErrNonBinaryImage, bounds.Min.X+x, bounds.Min.Y+y)
					}
					if bit == 0 {
						x++
						break
					}
					bit--
				}
				row[byteIdx] = out
			}
		}
	}
	return dst, ctx.Err()
}

// packWidePixels 直接验证并打包十六位灰度或四通道黑白像素，保留低字节检查
// 入参: ctx 取消上下文, dst 目标位图, pixels 像素缓冲, stride 行步长, bounds 源边界, step 每像素字节数
// 返回: *Image 黑白位图, error 错误信息
func packWidePixels(ctx context.Context, dst *Image, pixels []byte, stride int, bounds image.Rectangle, step int) (*Image, error) {
	w, h := bounds.Dx(), bounds.Dy()
	if w > int(^uint(0)>>1)/step || !validPixelBuffer(len(pixels), stride, w*step, h) {
		return nil, ErrInvalidImage
	}
	black, white := uint64(0), uint64(0xffff)
	if step == 8 {
		black, white = 0xffff000000000000, ^uint64(0)
	}
	for y := 0; y < h; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		row := dst.row(int32(y))
		src := pixels[y*stride : y*stride+w*step]
		for x := 0; x < w; {
			byteIdx := x >> 3
			var out byte
			for bit := uint(7); x < w; x++ {
				var value uint64
				if step == 8 {
					value = binary.LittleEndian.Uint64(src[x*step:])
				} else {
					value = uint64(binary.LittleEndian.Uint16(src[x*step:]))
				}
				switch value {
				case black:
					out |= 1 << bit
				case white:
				default:
					return nil, fmt.Errorf("%w at (%d, %d)", ErrNonBinaryImage, bounds.Min.X+x, bounds.Min.Y+y)
				}
				if bit == 0 {
					x++
					break
				}
				bit--
			}
			row[byteIdx] = out
		}
	}
	return dst, ctx.Err()
}

// packPalettedPixels 按调色板映射验证并打包黑白像素
// 入参: ctx 取消上下文, dst 目标位图, src 调色板图像
// 返回: *Image 黑白位图, error 错误信息
func packPalettedPixels(ctx context.Context, dst *Image, src *image.Paletted) (*Image, error) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if !validPixelBuffer(len(src.Pix), src.Stride, w, h) {
		return nil, ErrInvalidImage
	}
	var colors [256]byte
	palLen := min(len(src.Palette), 256)
	for i := 0; i < palLen; i++ {
		if src.Palette[i] == nil {
			continue
		}
		r, g, b, a := src.Palette[i].RGBA()
		if a != 0xffff || r != g || r != b || r != 0 && r != 0xffff {
			colors[i] = 1
		} else if r == 0 {
			colors[i] = 3
		} else {
			colors[i] = 2
		}
	}
	fastBinary := palLen >= 2 && colors[0] >= 2 && colors[1] >= 2
	invertMask := byte(0)
	if fastBinary && colors[0] == 3 {
		invertMask = 0xff
	}
	sameColor := fastBinary && colors[0] == colors[1]
	for y := 0; y < h; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		row := dst.row(int32(y))
		pix := src.Pix[y*src.Stride : y*src.Stride+w]
		x := 0
		if fastBinary {
			if sameColor {
				for ; x <= w-32; x += 32 {
					s := pix[x : x+32]
					if (binary.LittleEndian.Uint64(s[0:8])|binary.LittleEndian.Uint64(s[8:16])|binary.LittleEndian.Uint64(s[16:24])|binary.LittleEndian.Uint64(s[24:32]))&0xfefefefefefefefe != 0 {
						break
					}
					o := row[x>>3 : x>>3+4]
					o[0] = invertMask
					o[1] = invertMask
					o[2] = invertMask
					o[3] = invertMask
				}
				for ; x <= w-8; x += 8 {
					if binary.LittleEndian.Uint64(pix[x:])&0xfefefefefefefefe != 0 {
						break
					}
					row[x>>3] = invertMask
				}
			} else {
				for ; x <= w-32; x += 32 {
					s := pix[x : x+32]
					v0 := binary.LittleEndian.Uint64(s[0:8])
					v1 := binary.LittleEndian.Uint64(s[8:16])
					v2 := binary.LittleEndian.Uint64(s[16:24])
					v3 := binary.LittleEndian.Uint64(s[24:32])
					if (v0|v1|v2|v3)&0xfefefefefefefefe != 0 {
						break
					}
					o := row[x>>3 : x>>3+4]
					o[0] = byte((v0*0x8040201008040201)>>56) ^ invertMask
					o[1] = byte((v1*0x8040201008040201)>>56) ^ invertMask
					o[2] = byte((v2*0x8040201008040201)>>56) ^ invertMask
					o[3] = byte((v3*0x8040201008040201)>>56) ^ invertMask
				}
				for ; x <= w-8; x += 8 {
					v := binary.LittleEndian.Uint64(pix[x:])
					if v&0xfefefefefefefefe != 0 {
						break
					}
					row[x>>3] = byte((v*0x8040201008040201)>>56) ^ invertMask
				}
			}
		}
		if x < w {
			for byteIdx := x >> 3; x < w; byteIdx++ {
				var out byte
				for bit := uint(7); x < w; x++ {
					switch colors[pix[x]] {
					case 3:
						out |= 1 << bit
					case 2:
					case 1:
						return nil, fmt.Errorf("%w at (%d, %d)", ErrNonBinaryImage, src.Rect.Min.X+x, src.Rect.Min.Y+y)
					default:
						return nil, ErrInvalidImage
					}
					if bit == 0 {
						x++
						break
					}
					bit--
				}
				row[byteIdx] = out
			}
		}
	}
	return dst, ctx.Err()
}

// Binarize 将图像转换为黑白位图
// 在白色背景合成透明像素，亮度小于threshold为黑色，其余为白色，阈值0全部为白色
// 返回独立图像且原点为0，不修改src，转换会丢失灰度、颜色和透明度
// 编码时对转换后的位图保持无损
// 入参: src 图像, threshold 灰度阈值
// 返回: *Image 黑白位图, error 错误信息
func Binarize(src image.Image, threshold uint8) (*Image, error) {
	bounds, err := binarizeImageBounds(src)
	if err != nil {
		return nil, err
	}
	img := NewImage(int32(bounds.Dx()), int32(bounds.Dy()))
	if img == nil {
		return nil, ErrInvalidImage
	}
	switch src := src.(type) {
	case *Image:
		if src.stride < img.stride || int64(src.stride)*int64(src.height) > int64(len(src.data)) {
			return nil, ErrInvalidImage
		}
		if threshold != 0 {
			for y := int32(0); y < img.height; y++ {
				copy(img.row(y), src.row(y))
				if tail := uint(img.width & 7); tail != 0 {
					img.row(y)[img.stride-1] &= 0xff << (8 - tail)
				}
			}
		}
		return img, nil
	case *image.Gray:
		if !validPixelBuffer(len(src.Pix), src.Stride, int(img.width), int(img.height)) {
			return nil, ErrInvalidImage
		}
		if threshold == 0 {
			return img, nil
		}
		w, h := int(img.width), int(img.height)
		fullBytes := w >> 3
		for y := 0; y < h; y++ {
			row := img.row(int32(y))
			pixels := src.Pix[y*src.Stride : y*src.Stride+w]
			done := binarizeGrayRowSIMD(row, pixels, fullBytes, threshold)
			for x := done << 3; x < w; x++ {
				if pixels[x] < threshold {
					setPixelInRow(row, int32(x))
				}
			}
		}
		return img, nil
	case *image.RGBA:
		return binarizeRGBAPixels(img, src.Pix, src.Stride, threshold, true)
	case *image.NRGBA:
		return binarizeRGBAPixels(img, src.Pix, src.Stride, threshold, false)
	case *image.Paletted:
		return binarizePalettedPixels(img, src, threshold)
	}
	native, _ := src.(image.RGBA64Image)
	for y := int32(0); y < img.height; y++ {
		row := img.row(y)
		for x := int32(0); x < img.width; x++ {
			var r, g, b, a uint32
			if native != nil {
				pixel := native.RGBA64At(bounds.Min.X+int(x), bounds.Min.Y+int(y))
				r, g, b, a = uint32(pixel.R), uint32(pixel.G), uint32(pixel.B), uint32(pixel.A)
			} else {
				r, g, b, a = src.At(bounds.Min.X+int(x), bounds.Min.Y+int(y)).RGBA()
			}
			if binaryLuminance(r, g, b, a) < uint64(threshold) {
				setPixelInRow(row, x)
			}
		}
	}
	return img, nil
}

// binaryLuminance 计算预乘颜色在白色背景上的八位亮度
// 入参: r 红色分量, g 绿色分量, b 蓝色分量, a 透明度，分量范围为0至65535
// 返回: uint64 亮度值
func binaryLuminance(r, g, b, a uint32) uint64 {
	background := uint64(0xffff - a)
	return (19595*uint64(r) + 38470*uint64(g) + 7471*uint64(b) + background<<16 + 32768) >> 24
}

// binarizeRGBAPixels 将四通道像素合成到白色背景后按阈值二值化
// 入参: dst 目标位图, pixels 像素缓冲, stride 行步长, threshold 灰度阈值, premultiplied 颜色是否已预乘透明度
// 返回: *Image 黑白位图, error 错误信息
func binarizeRGBAPixels(dst *Image, pixels []byte, stride int, threshold uint8, premultiplied bool) (*Image, error) {
	w, h := int(dst.width), int(dst.height)
	if w > int(^uint(0)>>1)/4 || !validPixelBuffer(len(pixels), stride, w*4, h) {
		return nil, ErrInvalidImage
	}
	if threshold == 0 {
		return dst, nil
	}
	const alphaMask = 0xff000000ff000000
	limit := (uint64(threshold) << 24) - 32768
	limit32 := uint32(limit)
	threshS := uint32((limit + 256) / 257)
	thresh64 := uint64(threshold)
	fullBytes := w >> 3
	for y := 0; y < h; y++ {
		row := dst.row(int32(y))
		src := pixels[y*stride : y*stride+w*4]
		bytePos := 0
		for bytePos < fullBytes {
			done := binarizeRGBARowSIMD(row[bytePos:], src[bytePos<<5:], fullBytes-bytePos, threshS)
			bytePos += done
			if bytePos >= fullBytes {
				break
			}
			s := src[bytePos<<5 : (bytePos+1)<<5]
			q0 := binary.LittleEndian.Uint64(s[0:8])
			q1 := binary.LittleEndian.Uint64(s[8:16])
			q2 := binary.LittleEndian.Uint64(s[16:24])
			q3 := binary.LittleEndian.Uint64(s[24:32])
			if (q0 & q1 & q2 & q3 & alphaMask) == alphaMask {
				b0 := (uint64(5035915*uint32(s[0])+9886790*uint32(s[1])+1920047*uint32(s[2])) - limit) >> 63
				b1 := (uint64(5035915*uint32(s[4])+9886790*uint32(s[5])+1920047*uint32(s[6])) - limit) >> 63
				b2 := (uint64(5035915*uint32(s[8])+9886790*uint32(s[9])+1920047*uint32(s[10])) - limit) >> 63
				b3 := (uint64(5035915*uint32(s[12])+9886790*uint32(s[13])+1920047*uint32(s[14])) - limit) >> 63
				b4 := (uint64(5035915*uint32(s[16])+9886790*uint32(s[17])+1920047*uint32(s[18])) - limit) >> 63
				b5 := (uint64(5035915*uint32(s[20])+9886790*uint32(s[21])+1920047*uint32(s[22])) - limit) >> 63
				b6 := (uint64(5035915*uint32(s[24])+9886790*uint32(s[25])+1920047*uint32(s[26])) - limit) >> 63
				b7 := (uint64(5035915*uint32(s[28])+9886790*uint32(s[29])+1920047*uint32(s[30])) - limit) >> 63
				row[bytePos] = byte(b0<<7 | b1<<6 | b2<<5 | b3<<4 | b4<<3 | b5<<2 | b6<<1 | b7)
				bytePos++
				continue
			}
			var out byte
			for i := 0; i < 8; i++ {
				p := s[i*4 : i*4+4]
				a := uint32(p[3])
				if a == 255 {
					if 5035915*uint32(p[0])+9886790*uint32(p[1])+1920047*uint32(p[2]) < limit32 {
						out |= 1 << uint(7-i)
					}
				} else if a != 0 {
					r, g, b := uint32(p[0])*257, uint32(p[1])*257, uint32(p[2])*257
					if !premultiplied {
						r, g, b = r*a/255, g*a/255, b*a/255
					}
					if binaryLuminance(r, g, b, a*257) < thresh64 {
						out |= 1 << uint(7-i)
					}
				}
			}
			row[bytePos] = out
			bytePos++
		}
		if x := fullBytes << 3; x < w {
			var out byte
			for bit := uint(7); x < w; x, bit = x+1, bit-1 {
				p := src[x*4 : x*4+4]
				a := uint32(p[3])
				if a == 255 {
					if 5035915*uint32(p[0])+9886790*uint32(p[1])+1920047*uint32(p[2]) < limit32 {
						out |= 1 << bit
					}
				} else if a != 0 {
					r, g, b := uint32(p[0])*257, uint32(p[1])*257, uint32(p[2])*257
					if !premultiplied {
						r, g, b = r*a/255, g*a/255, b*a/255
					}
					if binaryLuminance(r, g, b, a*257) < thresh64 {
						out |= 1 << bit
					}
				}
			}
			row[fullBytes] = out
		}
	}
	return dst, nil
}

// binarizePalettedPixels 按需计算调色板颜色的二值化结果
// 入参: dst 目标位图, src 调色板图像, threshold 灰度阈值
// 返回: *Image 黑白位图, error 错误信息
func binarizePalettedPixels(dst *Image, src *image.Paletted, threshold uint8) (*Image, error) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if !validPixelBuffer(len(src.Pix), src.Stride, w, h) {
		return nil, ErrInvalidImage
	}
	var colors [256]byte
	for y := 0; y < h; y++ {
		row := dst.row(int32(y))
		for x, index := range src.Pix[y*src.Stride : y*src.Stride+w] {
			value := colors[index]
			if value == 0 {
				if int(index) >= len(src.Palette) || src.Palette[index] == nil {
					return nil, ErrInvalidImage
				}
				r, g, b, a := src.Palette[index].RGBA()
				value = 1
				if binaryLuminance(r, g, b, a) < uint64(threshold) {
					value = 2
				}
				colors[index] = value
			}
			if value == 2 {
				setPixelInRow(row, int32(x))
			}
		}
	}
	return dst, nil
}
