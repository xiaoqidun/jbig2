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
	"encoding/binary"
	"image"
	"unsafe"
)

// bytesOverlap 检查两个字节切片底层内存区间是否存在重叠
// 入参: a 切片a, b 切片b
// 返回: bool 是否存在内存重叠
func bytesOverlap(a, b []byte) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	pa := uintptr(unsafe.Pointer(unsafe.SliceData(a)))
	pb := uintptr(unsafe.Pointer(unsafe.SliceData(b)))
	return pa < pb+uintptr(len(b)) && pb < pa+uintptr(len(a))
}

// expandPackedToGrayGo 使用纯Go查表将1位打包位图按极性展开到目标8位灰度图像
// 入参: dst 目标灰度图像, pix 打包像素切片, width 宽度, height 高度, stride 行字节数, inverted 是否为0白1黑反相极性
func expandPackedToGrayGo(dst *image.Gray, pix []byte, width, height, stride int, inverted bool) {
	fullBytes := width >> 3
	var xorMask byte
	if !inverted {
		xorMask = 0xFF
	}
	for y := 0; y < height; y++ {
		src := pix[y*stride:]
		out := dst.Pix[y*dst.Stride:]
		byteIndex := 0
		for ; byteIndex+4 <= fullBytes; byteIndex += 4 {
			srcBlock := src[byteIndex : byteIndex+4]
			dstBlock := out[byteIndex<<3 : (byteIndex+4)<<3]
			binary.BigEndian.PutUint64(dstBlock, grayByteTable[srcBlock[0]^xorMask])
			binary.BigEndian.PutUint64(dstBlock[8:], grayByteTable[srcBlock[1]^xorMask])
			binary.BigEndian.PutUint64(dstBlock[16:], grayByteTable[srcBlock[2]^xorMask])
			binary.BigEndian.PutUint64(dstBlock[24:], grayByteTable[srcBlock[3]^xorMask])
		}
		for ; byteIndex < fullBytes; byteIndex++ {
			binary.BigEndian.PutUint64(out[byteIndex<<3:], grayByteTable[src[byteIndex]^xorMask])
		}
		for x := fullBytes << 3; x < width; x++ {
			out[x] = (((src[x>>3] ^ xorMask) >> uint(7-(x&7))) & 1) - 1
		}
	}
}

// expandPackedToGrayTail 补全SIMD向量展开后每行剩余的满字节与尾部不足8像素位
// 入参: dst 目标灰度图像, pix 打包像素切片, width 宽度, height 高度, stride 行字节数, startByte 起始字节偏移, inverted 是否为0白1黑反相极性
func expandPackedToGrayTail(dst *image.Gray, pix []byte, width, height, stride, startByte int, inverted bool) {
	fullBytes := width >> 3
	var xorMask byte
	if !inverted {
		xorMask = 0xFF
	}
	for y := 0; y < height; y++ {
		src := pix[y*stride:]
		out := dst.Pix[y*dst.Stride:]
		for byteIndex := startByte; byteIndex < fullBytes; byteIndex++ {
			binary.BigEndian.PutUint64(out[byteIndex<<3:], grayByteTable[src[byteIndex]^xorMask])
		}
		for x := fullBytes << 3; x < width; x++ {
			out[x] = (((src[x>>3] ^ xorMask) >> uint(7-(x&7))) & 1) - 1
		}
	}
}

// invertBytesGo 使用纯Go 64位字循环对字节切片按位取反
// 入参: data 目标字节切片
func invertBytesGo(data []byte) {
	n := len(data)
	idx := 0
	for ; idx+8 <= n; idx += 8 {
		binary.LittleEndian.PutUint64(data[idx:], ^binary.LittleEndian.Uint64(data[idx:]))
	}
	for ; idx < n; idx++ {
		data[idx] = ^data[idx]
	}
}

// composeAlignedRowsGo 使用纯Go 64位字循环按行组合连续字节区域
// 入参: dst 目标数据, src 源数据, dstStride 目标行步长, srcStride 源行步长, fullBytes 每行字节数, height 行数, op 组合操作
func composeAlignedRowsGo(dst, src []byte, dstStride, srcStride, fullBytes, height int, op ComposeOp) {
	switch op {
	case ComposeOr:
		for y := 0; y < height; y++ {
			s := src[y*srcStride:]
			d := dst[y*dstStride:]
			idx := 0
			for ; idx+8 <= fullBytes; idx += 8 {
				binary.LittleEndian.PutUint64(d[idx:], binary.LittleEndian.Uint64(d[idx:])|binary.LittleEndian.Uint64(s[idx:]))
			}
			for ; idx < fullBytes; idx++ {
				d[idx] |= s[idx]
			}
		}
	case ComposeAnd:
		for y := 0; y < height; y++ {
			s := src[y*srcStride:]
			d := dst[y*dstStride:]
			idx := 0
			for ; idx+8 <= fullBytes; idx += 8 {
				binary.LittleEndian.PutUint64(d[idx:], binary.LittleEndian.Uint64(d[idx:])&binary.LittleEndian.Uint64(s[idx:]))
			}
			for ; idx < fullBytes; idx++ {
				d[idx] &= s[idx]
			}
		}
	case ComposeXor:
		for y := 0; y < height; y++ {
			s := src[y*srcStride:]
			d := dst[y*dstStride:]
			idx := 0
			for ; idx+8 <= fullBytes; idx += 8 {
				binary.LittleEndian.PutUint64(d[idx:], binary.LittleEndian.Uint64(d[idx:])^binary.LittleEndian.Uint64(s[idx:]))
			}
			for ; idx < fullBytes; idx++ {
				d[idx] ^= s[idx]
			}
		}
	case ComposeXnor:
		for y := 0; y < height; y++ {
			s := src[y*srcStride:]
			d := dst[y*dstStride:]
			idx := 0
			for ; idx+8 <= fullBytes; idx += 8 {
				binary.LittleEndian.PutUint64(d[idx:], ^(binary.LittleEndian.Uint64(d[idx:]) ^ binary.LittleEndian.Uint64(s[idx:])))
			}
			for ; idx < fullBytes; idx++ {
				d[idx] = ^(d[idx] ^ s[idx])
			}
		}
	case ComposeReplace:
		for y := 0; y < height; y++ {
			copy(dst[y*dstStride:y*dstStride+fullBytes], src[y*srcStride:y*srcStride+fullBytes])
		}
	}
}
