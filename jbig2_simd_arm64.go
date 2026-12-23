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

//go:build arm64 && !purego

package jbig2

import "image"

// expandPackedToGrayNEON 使用NEON 128位向量按4字节到32字节批量展开打包位图
// 入参: dst 目标首地址, dstStride 目标行步长, src 源首地址, srcStride 源行步长, fullBytes 每行有效满字节数, height 行数, inverted 是否反相极性
//
//go:noescape
func expandPackedToGrayNEON(dst *byte, dstStride int, src *byte, srcStride int, fullBytes int, height int, inverted bool)

// invertBytesNEON 使用NEON 128位向量对连续字节切片按位取反
// 入参: dst 目标首地址, n 字节长度
//
//go:noescape
func invertBytesNEON(dst *byte, n int)

// composeAlignedNEON 使用NEON 128位向量按行执行对齐字节区域位运算组合
// 入参: dst 目标首地址, dstStride 目标行步长, src 源首地址, srcStride 源行步长, fullBytes 每行字节数, height 行数, op 组合操作编号
//
//go:noescape
func composeAlignedNEON(dst *byte, dstStride int, src *byte, srcStride int, fullBytes int, height int, op int)

// expandPackedToGray 将1位打包位图按极性展开到目标8位灰度图像
// 入参: dst 目标灰度图像, pix 打包像素切片, width 宽度, height 高度, stride 行字节数, inverted 是否为0白1黑反相极性
func expandPackedToGray(dst *image.Gray, pix []byte, width, height, stride int, inverted bool) {
	if width <= 0 || height <= 0 {
		return
	}
	fullBytes := width >> 3
	if fullBytes >= 4 && stride >= fullBytes && dst.Stride >= fullBytes<<3 &&
		len(pix) >= (height-1)*stride+fullBytes && len(dst.Pix) >= (height-1)*dst.Stride+(fullBytes<<3) {
		vecBytes := fullBytes &^ 3
		expandPackedToGrayNEON(&dst.Pix[0], dst.Stride, &pix[0], stride, vecBytes, height, inverted)
		if vecBytes == fullBytes && width&7 == 0 {
			return
		}
		expandPackedToGrayTail(dst, pix, width, height, stride, vecBytes, inverted)
		return
	}
	expandPackedToGrayGo(dst, pix, width, height, stride, inverted)
}

// invertBytes 对字节切片按位取反，使用NEON 128位向量快路径
// 入参: data 目标字节切片
func invertBytes(data []byte) {
	if len(data) >= 16 {
		invertBytesNEON(&data[0], len(data))
		return
	}
	invertBytesGo(data)
}

// composeAlignedRows 按行组合字节对齐的连续位图区域，使用NEON 128位向量快路径
// 入参: dst 目标数据, src 源数据, dstStride 目标行步长, srcStride 源行步长, fullBytes 每行字节数, height 行数, op 组合操作
func composeAlignedRows(dst, src []byte, dstStride, srcStride, fullBytes, height int, op ComposeOp) {
	if fullBytes <= 0 || height <= 0 {
		return
	}
	if fullBytes >= 16 && dstStride >= fullBytes && srcStride >= fullBytes {
		dstNeed := (height-1)*dstStride + fullBytes
		srcNeed := (height-1)*srcStride + fullBytes
		if len(dst) >= dstNeed && len(src) >= srcNeed && !bytesOverlap(dst[:dstNeed], src[:srcNeed]) {
			composeAlignedNEON(&dst[0], dstStride, &src[0], srcStride, fullBytes, height, int(op))
			return
		}
	}
	composeAlignedRowsGo(dst, src, dstStride, srcStride, fullBytes, height, op)
}
