// Copyright 2026 肖其顿 (XIAO QI DUN)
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
	"encoding/binary"
	"image"
	"image/color"
)

// Image 每像素1位的黑白图像
// 按行存储，每字节从高位到低位排列，0表示白色，1表示黑色，行尾按字节补齐
type Image struct {
	width  int32
	height int32
	stride int32
	data   []byte
}

// ColorModel 获取标准库颜色模型
// 返回: color.Model 灰度颜色模型
func (i *Image) ColorModel() color.Model {
	return color.GrayModel
}

// Bounds 获取标准库图像边界
// 图像原点为0，接收者为nil时返回空边界
// 返回: image.Rectangle 图像边界
func (i *Image) Bounds() image.Rectangle {
	if i == nil {
		return image.Rectangle{}
	}
	return image.Rect(0, 0, int(i.width), int(i.height))
}

// At 获取标准库像素颜色
// 位值0为白色，位值1为黑色，坐标越界或接收者为nil时返回零值灰度颜色
// 入参: x 横坐标, y 纵坐标
// 返回: color.Color 像素颜色
func (i *Image) At(x, y int) color.Color {
	return i.GrayAt(x, y)
}

// GrayAt 获取标准库灰度像素颜色
// 位值0为白色，位值1为黑色，坐标越界或接收者为nil时返回零值灰度颜色
// 入参: x 横坐标, y 纵坐标
// 返回: color.Gray 灰度像素颜色
func (i *Image) GrayAt(x, y int) color.Gray {
	if i == nil || x < 0 || y < 0 || x >= int(i.width) || y >= int(i.height) {
		return color.Gray{}
	}
	bit := (i.data[int32(y)*i.stride+int32(x>>3)] >> uint(7-(x&7))) & 1
	return color.Gray{Y: bit - 1}
}

// RGBA64At 获取标准库16位RGBA像素颜色
// 位值0为白色，位值1为黑色，坐标越界或接收者为nil时返回零值颜色
// 入参: x 横坐标, y 纵坐标
// 返回: color.RGBA64 像素颜色
func (i *Image) RGBA64At(x, y int) color.RGBA64 {
	if i == nil || x < 0 || y < 0 || x >= int(i.width) || y >= int(i.height) {
		return color.RGBA64{}
	}
	bit := (i.data[int32(y)*i.stride+int32(x>>3)] >> uint(7-(x&7))) & 1
	v := uint16(bit) - 1
	return color.RGBA64{R: v, G: v, B: v, A: 0xffff}
}

// Opaque 返回图像是否完全不透明
// 返回: bool 恒返回true
func (i *Image) Opaque() bool {
	return true
}

// NewImage 创建新图像
// 初始像素为白色，尺寸无效或超出支持范围时返回nil
// 入参: width 宽度, height 高度
// 返回: *Image 图像
func NewImage(width, height int32) *Image {
	if width <= 0 || height <= 0 {
		return nil
	}
	stride := (width + 7) / 8
	if stride <= 0 || height > 2147483647/stride {
		return nil
	}
	size := stride * height
	data := make([]byte, size)
	return &Image{
		width:  width,
		height: height,
		stride: stride,
		data:   data,
	}
}

// reuseImage 复用图像缓冲
// 入参: image 图像, width 宽度, height 高度
// 返回: *Image 图像
func reuseImage(image *Image, width, height int32) *Image {
	if image == nil || width <= 0 || height <= 0 {
		return NewImage(width, height)
	}
	stride := (width + 7) / 8
	size := int(stride * height)
	if size > cap(image.data) {
		image.data = make([]byte, size)
	} else {
		image.data = image.data[:size]
		clear(image.data)
	}
	image.width = width
	image.height = height
	image.stride = stride
	return image
}

// Width 获取宽度
// 返回: int32 宽度
func (i *Image) Width() int32 {
	return i.width
}

// Height 获取高度
// 返回: int32 高度
func (i *Image) Height() int32 {
	return i.height
}

// Stride 获取每行占用的字节数
// 返回: int32 行字节数
func (i *Image) Stride() int32 {
	return i.stride
}

// Data 获取打包的像素数据
// 返回内部切片而非副本，修改切片会改变图像，Expand可能更换底层数据
// 返回: []byte 数据切片
func (i *Image) Data() []byte {
	return i.data
}

// RowBytes 获取指定行的1位打包只读视图
// 返回长度和容量均为行字节数的内部切片，不复制数据，行号越界或接收者为nil时返回nil
// 入参: y 纵坐标
// 返回: []byte 行数据切片
func (i *Image) RowBytes(y int) []byte {
	if i == nil || y < 0 || y >= int(i.height) {
		return nil
	}
	start := int(int32(y) * i.stride)
	end := start + int(i.stride)
	if end > len(i.data) {
		return nil
	}
	return i.data[start:end:end]
}

// row 获取图像行数据
// 入参: y 纵坐标
// 返回: []byte 行数据
func (i *Image) row(y int32) []byte {
	if uint32(y) >= uint32(i.height) {
		return nil
	}
	start := y * i.stride
	return i.data[start : start+i.stride]
}

// getPixelFromRow 获取行内像素
// 入参: row 行数据, x 横坐标, width 行宽度
// 返回: uint32 像素值
func getPixelFromRow(row []byte, x, width int32) uint32 {
	if row == nil || uint32(x) >= uint32(width) {
		return 0
	}
	return uint32((row[x>>3] >> uint(7-(x&7))) & 1)
}

// getPixelFromRowUnchecked 获取有效坐标的行内像素
// 入参: row 行数据, x 横坐标
// 返回: uint32 像素值
func getPixelFromRowUnchecked(row []byte, x int32) uint32 {
	return uint32((row[x>>3] >> uint(7-(x&7))) & 1)
}

// setPixelInRow 设置行内前景像素
// 入参: row 行数据, x 横坐标
func setPixelInRow(row []byte, x int32) {
	row[x>>3] |= 1 << uint(7-(x&7))
}

// GetPixel 获取像素值
// 坐标越界时返回0
// 入参: x 横坐标, y 纵坐标
// 返回: int 像素值
func (i *Image) GetPixel(x, y int32) int {
	if x < 0 || x >= i.width || y < 0 || y >= i.height {
		return 0
	}
	byteIdx := y*i.stride + (x >> 3)
	bitIdx := 7 - (x & 7)
	return int((i.data[byteIdx] >> bitIdx) & 1)
}

// SetPixel 设置像素值
// 非零值写为1，坐标越界时不修改图像
// 入参: x 横坐标, y 纵坐标, v 像素值
func (i *Image) SetPixel(x, y int32, v int) {
	if x < 0 || x >= i.width || y < 0 || y >= i.height {
		return
	}
	byteIdx := y*i.stride + (x >> 3)
	bitIdx := 7 - (x & 7)
	mask := byte(1 << bitIdx)
	if v != 0 {
		i.data[byteIdx] |= mask
	} else {
		i.data[byteIdx] &^= mask
	}
}

// Fill 填充图像
// 入参: v 填充值
func (i *Image) Fill(v bool) {
	if !v {
		clear(i.data)
		return
	}
	for idx := range i.data {
		i.data[idx] = 0xFF
	}
}

// Invert 反转图像像素
func (i *Image) Invert() {
	for idx := range i.data {
		i.data[idx] = ^i.data[idx]
	}
}

// ComposeTo 将当前图像组合到目标图像
// 入参: dst 目标图像, x 横坐标, y 纵坐标, op 组合操作
func (i *Image) ComposeTo(dst *Image, x, y int32, op ComposeOp) {
	if i == nil || dst == nil {
		return
	}
	if op < ComposeOr || op > ComposeReplace {
		return
	}
	if i != dst && i.width > 0 && i.height > 0 && x >= 0 && y >= 0 &&
		int64(x)+int64(i.width) <= int64(dst.width) && int64(y)+int64(i.height) <= int64(dst.height) {
		i.composeFastTo(dst, x, y, op)
		return
	}
	srcX0 := int64(0)
	srcY0 := int64(0)
	srcX1 := int64(i.width)
	srcY1 := int64(i.height)
	if x < 0 {
		srcX0 = -int64(x)
	}
	if y < 0 {
		srcY0 = -int64(y)
	}
	if right := int64(x) + srcX1; right > int64(dst.width) {
		srcX1 = int64(dst.width) - int64(x)
	}
	if bottom := int64(y) + srcY1; bottom > int64(dst.height) {
		srcY1 = int64(dst.height) - int64(y)
	}
	if srcX0 >= srcX1 || srcY0 >= srcY1 {
		return
	}
	startX := int32(srcX0)
	endX := int32(srcX1)
	for srcY := int32(srcY0); srcY < int32(srcY1); srcY++ {
		dstY := y + srcY
		srcX := startX
		if x&7 == 0 && srcX&7 == 0 {
			byteCount := (endX - srcX) >> 3
			if byteCount > 0 {
				srcIndex := srcY*i.stride + (srcX >> 3)
				dstIndex := dstY*dst.stride + ((x + srcX) >> 3)
				composeBytes(
					dst.data[dstIndex:dstIndex+byteCount],
					i.data[srcIndex:srcIndex+byteCount],
					op,
				)
				srcX += byteCount << 3
			}
		}
		for srcX < endX {
			dstX := x + srcX
			count := int32(8 - (dstX & 7))
			if remaining := endX - srcX; count > remaining {
				count = remaining
			}
			shift := uint(8 - (dstX & 7) - count)
			mask := byte((uint16(1<<count) - 1) << shift)
			srcBits := i.readBits(srcX, srcY, count) << shift
			dstIndex := dstY*dst.stride + (dstX >> 3)
			dst.data[dstIndex] = composeByte(dst.data[dstIndex], srcBits, mask, op)
			srcX += count
		}
	}
}

// composeFastTo 使用64位字快路径将完全落在目标范围内的图像合成到目标位置
// 入参: dst 目标图像, x 横坐标, y 纵坐标, op 组合操作
func (i *Image) composeFastTo(dst *Image, x, y int32, op ComposeOp) {
	shift := uint(x & 7)
	xByte := x >> 3
	if shift == 0 {
		i.composeAlignedTo(dst, xByte, y, op)
		return
	}
	if i.width <= 56 {
		i.composeNarrowTo(dst, xByte, y, shift, op)
		return
	}
	i.composeWideTo(dst, xByte, y, shift, op)
}

// composeAlignedTo 将字节对齐的源图像按64位字批量合成到目标图像
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, op 组合操作
func (i *Image) composeAlignedTo(dst *Image, xByte, y int32, op ComposeOp) {
	fullBytes := i.width >> 3
	tailBits := i.width & 7
	tailMask := byte(0xff << uint(8-tailBits))
	switch op {
	case ComposeOr:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
				word := binary.LittleEndian.Uint64(dstRow[byteIndex:]) | binary.LittleEndian.Uint64(src[byteIndex:])
				binary.LittleEndian.PutUint64(dstRow[byteIndex:], word)
			}
			for ; byteIndex < fullBytes; byteIndex++ {
				dstRow[byteIndex] |= src[byteIndex]
			}
			if tailBits != 0 {
				dstRow[fullBytes] |= src[fullBytes] & tailMask
			}
		}
	case ComposeAnd:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
				word := binary.LittleEndian.Uint64(dstRow[byteIndex:]) & binary.LittleEndian.Uint64(src[byteIndex:])
				binary.LittleEndian.PutUint64(dstRow[byteIndex:], word)
			}
			for ; byteIndex < fullBytes; byteIndex++ {
				dstRow[byteIndex] &= src[byteIndex]
			}
			if tailBits != 0 {
				dstRow[fullBytes] &= (src[fullBytes] & tailMask) | ^tailMask
			}
		}
	case ComposeXor:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
				word := binary.LittleEndian.Uint64(dstRow[byteIndex:]) ^ binary.LittleEndian.Uint64(src[byteIndex:])
				binary.LittleEndian.PutUint64(dstRow[byteIndex:], word)
			}
			for ; byteIndex < fullBytes; byteIndex++ {
				dstRow[byteIndex] ^= src[byteIndex]
			}
			if tailBits != 0 {
				dstRow[fullBytes] ^= src[fullBytes] & tailMask
			}
		}
	case ComposeXnor:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
				word := ^(binary.LittleEndian.Uint64(dstRow[byteIndex:]) ^ binary.LittleEndian.Uint64(src[byteIndex:]))
				binary.LittleEndian.PutUint64(dstRow[byteIndex:], word)
			}
			for ; byteIndex < fullBytes; byteIndex++ {
				dstRow[byteIndex] = ^(dstRow[byteIndex] ^ src[byteIndex])
			}
			if tailBits != 0 {
				dstRow[fullBytes] ^= tailMask &^ src[fullBytes]
			}
		}
	case ComposeReplace:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			if fullBytes > 0 {
				copy(dstRow[:fullBytes], src[:fullBytes])
			}
			if tailBits != 0 {
				dstRow[fullBytes] = (dstRow[fullBytes] &^ tailMask) | (src[fullBytes] & tailMask)
			}
		}
	}
}

// composeNarrowTo 使用单次uint64移位合成宽度不超过56像素的非对齐位图
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, shift 位右移量, op 组合操作
func (i *Image) composeNarrowTo(dst *Image, xByte, y int32, shift uint, op ComposeOp) {
	srcBytes := (i.width + 7) >> 3
	srcMask := ^uint64(0) << uint(64-i.width)
	dstMask := srcMask >> shift
	if xByte+8 <= dst.stride {
		switch op {
		case ComposeOr:
			srcY := int32(0)
			for ; srcY < i.height && int(srcY*i.stride)+8 <= len(i.data); srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (binary.BigEndian.Uint64(src) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)|shifted)
			}
			for ; srcY < i.height; srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (loadBigEndianBytes(src, srcBytes) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)|shifted)
			}
		case ComposeAnd:
			invMask := ^dstMask
			srcY := int32(0)
			for ; srcY < i.height && int(srcY*i.stride)+8 <= len(i.data); srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (binary.BigEndian.Uint64(src) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)&(shifted|invMask))
			}
			for ; srcY < i.height; srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (loadBigEndianBytes(src, srcBytes) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)&(shifted|invMask))
			}
		case ComposeXor:
			srcY := int32(0)
			for ; srcY < i.height && int(srcY*i.stride)+8 <= len(i.data); srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (binary.BigEndian.Uint64(src) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^shifted)
			}
			for ; srcY < i.height; srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (loadBigEndianBytes(src, srcBytes) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^shifted)
			}
		case ComposeXnor:
			srcY := int32(0)
			for ; srcY < i.height && int(srcY*i.stride)+8 <= len(i.data); srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (binary.BigEndian.Uint64(src) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^(dstMask&^shifted))
			}
			for ; srcY < i.height; srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (loadBigEndianBytes(src, srcBytes) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^(dstMask&^shifted))
			}
		case ComposeReplace:
			srcY := int32(0)
			for ; srcY < i.height && int(srcY*i.stride)+8 <= len(i.data); srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (binary.BigEndian.Uint64(src) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, (binary.BigEndian.Uint64(dstRow)&^dstMask)|shifted)
			}
			for ; srcY < i.height; srcY++ {
				src := i.data[srcY*i.stride:]
				dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
				shifted := (loadBigEndianBytes(src, srcBytes) & srcMask) >> shift
				binary.BigEndian.PutUint64(dstRow, (binary.BigEndian.Uint64(dstRow)&^dstMask)|shifted)
			}
		}
		return
	}
	dstSpan := (int32(shift) + i.width + 7) >> 3
	for srcY := int32(0); srcY < i.height; srcY++ {
		src := i.data[srcY*i.stride:]
		dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
		shifted := (loadBigEndianBytes(src, srcBytes) & srcMask) >> shift
		for k := int32(0); k < dstSpan; k++ {
			bitShift := uint(56 - k*8)
			dstRow[k] = composeByte(dstRow[k], byte(shifted>>bitShift), byte(dstMask>>bitShift), op)
		}
	}
}

// composeWideTo 使用64位滚动移位合成宽于56像素的非对齐位图
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, shift 位右移量, op 组合操作
func (i *Image) composeWideTo(dst *Image, xByte, y int32, shift uint, op ComposeOp) {
	fullBytes := i.width >> 3
	tailBits := i.width & 7
	tailMask := byte(0xff << uint(8-tailBits))
	invShift := 64 - shift
	invByteShift := 8 - shift
	firstMask := ^uint64(0) >> shift
	lowMask := byte(0xff >> shift)
	carryMask := byte(0xff << invByteShift)
	switch op {
	case ComposeOr:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			var carry uint64
			for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
				word := binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])|carry|(word>>shift))
				carry = word << invShift
			}
			if byteIndex > 0 {
				dstRow[byteIndex] |= byte(carry >> 56)
			}
			for ; byteIndex < fullBytes; byteIndex++ {
				v := src[byteIndex]
				dstRow[byteIndex] |= v >> shift
				dstRow[byteIndex+1] |= v << invByteShift
			}
			if tailBits != 0 {
				v := src[fullBytes] & tailMask
				dstRow[fullBytes] |= v >> shift
				if int32(shift)+tailBits > 8 {
					dstRow[fullBytes+1] |= v << invByteShift
				}
			}
		}
	case ComposeAnd:
		invFirstMask := ^firstMask
		invLowMask := ^lowMask
		invCarryMask := ^carryMask
		m0 := byte(0xff << uint(8-min(int32(shift)+tailBits, 8)))
		invM0 := ^m0
		rem := int32(shift) + tailBits - 8
		var invM1 byte
		if rem > 0 {
			invM1 = ^byte(0xff << uint(8-rem))
		}
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			var carry uint64
			if fullBytes >= 8 {
				word := binary.BigEndian.Uint64(src)
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)&((word>>shift)|invFirstMask))
				carry = word << invShift
				byteIndex = 8
				for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
					word = binary.BigEndian.Uint64(src[byteIndex:])
					binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])&(carry|(word>>shift)))
					carry = word << invShift
				}
			}
			prevCarry := byte(carry >> 56)
			hasCarry := byteIndex > 0
			for ; byteIndex < fullBytes; byteIndex++ {
				v := src[byteIndex]
				if hasCarry {
					dstRow[byteIndex] &= prevCarry | (v >> shift)
				} else {
					dstRow[byteIndex] &= (v >> shift) | invLowMask
					hasCarry = true
				}
				prevCarry = v << invByteShift
			}
			if tailBits == 0 {
				dstRow[fullBytes] &= prevCarry | invCarryMask
				continue
			}
			tailVal := src[fullBytes] & tailMask
			dstRow[fullBytes] &= prevCarry | (tailVal >> shift) | invM0
			if rem > 0 {
				dstRow[fullBytes+1] &= (tailVal << invByteShift) | invM1
			}
		}
	case ComposeXor:
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			var carry uint64
			for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
				word := binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])^carry^(word>>shift))
				carry = word << invShift
			}
			if byteIndex > 0 {
				dstRow[byteIndex] ^= byte(carry >> 56)
			}
			for ; byteIndex < fullBytes; byteIndex++ {
				v := src[byteIndex]
				dstRow[byteIndex] ^= v >> shift
				dstRow[byteIndex+1] ^= v << invByteShift
			}
			if tailBits != 0 {
				v := src[fullBytes] & tailMask
				dstRow[fullBytes] ^= v >> shift
				if int32(shift)+tailBits > 8 {
					dstRow[fullBytes+1] ^= v << invByteShift
				}
			}
		}
	case ComposeXnor:
		m0 := byte(0xff << uint(8-min(int32(shift)+tailBits, 8)))
		rem := int32(shift) + tailBits - 8
		var m1 byte
		if rem > 0 {
			m1 = byte(0xff << uint(8-rem))
		}
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			var carry uint64
			if fullBytes >= 8 {
				word := binary.BigEndian.Uint64(src)
				binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^(firstMask&^(word>>shift)))
				carry = word << invShift
				byteIndex = 8
				for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
					word = binary.BigEndian.Uint64(src[byteIndex:])
					binary.BigEndian.PutUint64(dstRow[byteIndex:], ^(binary.BigEndian.Uint64(dstRow[byteIndex:]) ^ (carry | (word >> shift))))
					carry = word << invShift
				}
			}
			prevCarry := byte(carry >> 56)
			hasCarry := byteIndex > 0
			for ; byteIndex < fullBytes; byteIndex++ {
				v := src[byteIndex]
				if hasCarry {
					dstRow[byteIndex] = ^(dstRow[byteIndex] ^ (prevCarry | (v >> shift)))
				} else {
					dstRow[byteIndex] ^= lowMask &^ (v >> shift)
					hasCarry = true
				}
				prevCarry = v << invByteShift
			}
			if tailBits == 0 {
				dstRow[fullBytes] ^= carryMask &^ prevCarry
				continue
			}
			tailVal := src[fullBytes] & tailMask
			dstRow[fullBytes] ^= m0 &^ (prevCarry | (tailVal >> shift))
			if rem > 0 {
				dstRow[fullBytes+1] ^= m1 &^ (tailVal << invByteShift)
			}
		}
	case ComposeReplace:
		m0 := byte(0xff << uint(8-min(int32(shift)+tailBits, 8)))
		rem := int32(shift) + tailBits - 8
		var m1 byte
		if rem > 0 {
			m1 = byte(0xff << uint(8-rem))
		}
		for srcY := int32(0); srcY < i.height; srcY++ {
			src := i.data[srcY*i.stride:]
			dstRow := dst.data[(y+srcY)*dst.stride+xByte:]
			byteIndex := int32(0)
			var carry uint64
			if fullBytes >= 8 {
				word := binary.BigEndian.Uint64(src)
				binary.BigEndian.PutUint64(dstRow, (binary.BigEndian.Uint64(dstRow)&^firstMask)|(word>>shift))
				carry = word << invShift
				byteIndex = 8
				for ; byteIndex+8 <= fullBytes; byteIndex += 8 {
					word = binary.BigEndian.Uint64(src[byteIndex:])
					binary.BigEndian.PutUint64(dstRow[byteIndex:], carry|(word>>shift))
					carry = word << invShift
				}
			}
			prevCarry := byte(carry >> 56)
			hasCarry := byteIndex > 0
			for ; byteIndex < fullBytes; byteIndex++ {
				v := src[byteIndex]
				if hasCarry {
					dstRow[byteIndex] = prevCarry | (v >> shift)
				} else {
					dstRow[byteIndex] = (dstRow[byteIndex] &^ lowMask) | (v >> shift)
					hasCarry = true
				}
				prevCarry = v << invByteShift
			}
			if tailBits == 0 {
				dstRow[fullBytes] = (dstRow[fullBytes] &^ carryMask) | prevCarry
				continue
			}
			tailVal := src[fullBytes] & tailMask
			dstRow[fullBytes] = (dstRow[fullBytes] &^ m0) | prevCarry | (tailVal >> shift)
			if rem > 0 {
				dstRow[fullBytes+1] = (dstRow[fullBytes+1] &^ m1) | (tailVal << invByteShift)
			}
		}
	}
}

// loadBigEndianBytes 将1至7字节按大端序加载至uint64高位
// 入参: src 源切片, n 字节数
// 返回: uint64 高位对齐的字节值
func loadBigEndianBytes(src []byte, n int32) uint64 {
	switch n {
	case 1:
		return uint64(src[0]) << 56
	case 2:
		return uint64(binary.BigEndian.Uint16(src)) << 48
	case 3:
		return uint64(binary.BigEndian.Uint16(src))<<48 | uint64(src[2])<<40
	case 4:
		return uint64(binary.BigEndian.Uint32(src)) << 32
	case 5:
		return uint64(binary.BigEndian.Uint32(src))<<32 | uint64(src[4])<<24
	case 6:
		return uint64(binary.BigEndian.Uint32(src))<<32 | uint64(binary.BigEndian.Uint16(src[4:]))<<16
	default:
		return uint64(binary.BigEndian.Uint32(src))<<32 | uint64(binary.BigEndian.Uint16(src[4:]))<<16 | uint64(src[6])<<8
	}
}

// storeBigEndianBytes 将uint64高位对齐的1至7字节按大端序写入目标切片
// 入参: dst 目标切片, n 字节数, val 高位对齐的字节值
func storeBigEndianBytes(dst []byte, n int32, val uint64) {
	switch n {
	case 1:
		dst[0] = byte(val >> 56)
	case 2:
		binary.BigEndian.PutUint16(dst, uint16(val>>48))
	case 3:
		binary.BigEndian.PutUint16(dst, uint16(val>>48))
		dst[2] = byte(val >> 40)
	case 4:
		binary.BigEndian.PutUint32(dst, uint32(val>>32))
	case 5:
		binary.BigEndian.PutUint32(dst, uint32(val>>32))
		dst[4] = byte(val >> 24)
	case 6:
		binary.BigEndian.PutUint32(dst, uint32(val>>32))
		binary.BigEndian.PutUint16(dst[4:], uint16(val>>16))
	default:
		binary.BigEndian.PutUint32(dst, uint32(val>>32))
		binary.BigEndian.PutUint16(dst[4:], uint16(val>>16))
		dst[6] = byte(val >> 8)
	}
}

// composeBytes 组合连续字节
// 入参: dst 目标数据, src 源数据, op 组合操作
func composeBytes(dst, src []byte, op ComposeOp) {
	n := len(src)
	switch op {
	case ComposeOr:
		idx := 0
		for ; idx+8 <= n; idx += 8 {
			binary.LittleEndian.PutUint64(dst[idx:], binary.LittleEndian.Uint64(dst[idx:])|binary.LittleEndian.Uint64(src[idx:]))
		}
		for ; idx < n; idx++ {
			dst[idx] |= src[idx]
		}
	case ComposeAnd:
		idx := 0
		for ; idx+8 <= n; idx += 8 {
			binary.LittleEndian.PutUint64(dst[idx:], binary.LittleEndian.Uint64(dst[idx:])&binary.LittleEndian.Uint64(src[idx:]))
		}
		for ; idx < n; idx++ {
			dst[idx] &= src[idx]
		}
	case ComposeXor:
		idx := 0
		for ; idx+8 <= n; idx += 8 {
			binary.LittleEndian.PutUint64(dst[idx:], binary.LittleEndian.Uint64(dst[idx:])^binary.LittleEndian.Uint64(src[idx:]))
		}
		for ; idx < n; idx++ {
			dst[idx] ^= src[idx]
		}
	case ComposeXnor:
		idx := 0
		for ; idx+8 <= n; idx += 8 {
			binary.LittleEndian.PutUint64(dst[idx:], ^(binary.LittleEndian.Uint64(dst[idx:]) ^ binary.LittleEndian.Uint64(src[idx:])))
		}
		for ; idx < n; idx++ {
			dst[idx] = ^(dst[idx] ^ src[idx])
		}
	case ComposeReplace:
		copy(dst, src)
	}
}

// readBits 读取同一行内最多8位
// 入参: x 横坐标, y 纵坐标, count 位数
// 返回: byte 位数据
func (i *Image) readBits(x, y, count int32) byte {
	index := y*i.stride + (x >> 3)
	shift := x & 7
	bits := uint16(i.data[index]) << 8
	if shift+count > 8 {
		bits |= uint16(i.data[index+1])
	}
	return byte(bits >> uint(16-shift-count))
}

// composeByte 组合一个字节中的有效位
// 入参: dst 目标数据, src 源数据, mask 有效位, op 组合操作
// 返回: byte 组合结果
func composeByte(dst, src, mask byte, op ComposeOp) byte {
	var result byte
	switch op {
	case ComposeOr:
		result = dst | src
	case ComposeAnd:
		result = dst & src
	case ComposeXor:
		result = dst ^ src
	case ComposeXnor:
		result = ^(dst ^ src)
	case ComposeReplace:
		result = src
	}
	return (dst &^ mask) | (result & mask)
}

// ComposeFrom 从源图像组合到当前图像
// 入参: x 横坐标, y 纵坐标, src 源图像, op 组合操作
func (i *Image) ComposeFrom(x, y int32, src *Image, op ComposeOp) {
	if src != nil {
		src.ComposeTo(i, x, y, op)
	}
}

// SubImage 获取子图像
// 返回独立副本，超出源图像的区域填充白色，尺寸无效时返回nil
// 入参: x 横坐标, y 纵坐标, w 宽度, h 高度
// 返回: *Image 子图像
func (i *Image) SubImage(x, y, w, h int32) *Image {
	if w <= 0 || h <= 0 {
		return nil
	}
	sub := NewImage(w, h)
	if sub == nil {
		return nil
	}
	i.ComposeTo(sub, -x, -y, ComposeReplace)
	return sub
}

// Expand 扩展图像高度
// 入参: height 新高度, defaultPixel 默认填充值
func (i *Image) Expand(height int32, defaultPixel bool) {
	if height <= i.height || height > 2147483647/i.stride {
		return
	}
	oldSize := len(i.data)
	newSize := int(i.stride * height)
	if newSize > cap(i.data) {
		capacity := cap(i.data) * 2
		if capacity < newSize {
			capacity = newSize
		}
		newData := make([]byte, newSize, capacity)
		copy(newData, i.data)
		i.data = newData
	} else {
		i.data = i.data[:newSize]
	}
	if defaultPixel {
		for idx := oldSize; idx < newSize; idx++ {
			i.data[idx] = 0xFF
		}
	} else {
		clear(i.data[oldSize:newSize])
	}
	i.height = height
}

// Duplicate 复制图像
// 返回包含独立像素数据的副本，接收者为nil时返回nil
// 返回: *Image 新图像
func (i *Image) Duplicate() *Image {
	if i == nil {
		return nil
	}
	newImg := NewImage(i.width, i.height)
	if newImg != nil {
		copy(newImg.data, i.data)
	}
	return newImg
}

// CopyLine 将指定源行复制到目标行
// 入参: h 目标行号, srcH 源行号
func (i *Image) CopyLine(h, srcH int32) {
	if h < 0 || h >= i.height || srcH < 0 || srcH >= i.height {
		return
	}
	start := h * i.stride
	end := start + i.stride
	srcStart := srcH * i.stride
	srcEnd := srcStart + i.stride
	copy(i.data[start:end], i.data[srcStart:srcEnd])
}
