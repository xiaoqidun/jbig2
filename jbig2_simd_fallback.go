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

//go:build (!amd64 && !arm64) || purego

package jbig2

import "image"

// expandPackedToGray 将1位打包位图按极性展开到目标8位灰度图像
// 入参: dst 目标灰度图像, pix 打包像素切片, width 宽度, height 高度, stride 行字节数, inverted 是否为0白1黑反相极性
func expandPackedToGray(dst *image.Gray, pix []byte, width, height, stride int, inverted bool) {
	if width <= 0 || height <= 0 {
		return
	}
	expandPackedToGrayGo(dst, pix, width, height, stride, inverted)
}

// invertBytes 对字节切片按位取反
// 入参: data 目标字节切片
func invertBytes(data []byte) {
	invertBytesGo(data)
}

// composeAlignedRows 按行组合字节对齐的连续位图区域
// 入参: dst 目标数据, src 源数据, dstStride 目标行步长, srcStride 源行步长, fullBytes 每行字节数, height 行数, op 组合操作
func composeAlignedRows(dst, src []byte, dstStride, srcStride, fullBytes, height int, op ComposeOp) {
	if fullBytes <= 0 || height <= 0 {
		return
	}
	composeAlignedRowsGo(dst, src, dstStride, srcStride, fullBytes, height, op)
}

// hasWideSIMD 在非SIMD或purego构建下返回false
// 返回: bool 始终返回false
func hasWideSIMD() bool {
	return false
}

// composeWideSIMD 在非SIMD或purego构建下返回false以回退纯Go合成路径
// 入参: dst 目标数据, src 源数据, dstStride 目标行步长, srcStride 源行步长, width 像素宽度, height 行数, shift 位右移量, op 组合操作
// 返回: bool 始终返回false
func composeWideSIMD(dst, src []byte, dstStride, srcStride, width, height int, shift uint, op ComposeOp) bool {
	return false
}

// binarizeGrayRowSIMD 在非SIMD或purego构建下返回0以回退纯Go路径
// 入参: dst 目标行字节切片, src 源灰度像素切片, fullBytes 满字节数, threshold 灰度阈值
// 返回: int 始终返回0
func binarizeGrayRowSIMD(dst, src []byte, fullBytes int, threshold uint8) int {
	return 0
}

// binarizeRGBARowSIMD 在非SIMD或purego构建下返回0以回退纯Go路径
// 入参: dst 目标行字节切片, src 源四通道像素切片, fullBytes 满字节数, threshS 等价定点亮度阈值
// 返回: int 始终返回0
func binarizeRGBARowSIMD(dst, src []byte, fullBytes int, threshS uint32) int {
	return 0
}

// packRGBARowSIMD 在非SIMD或purego构建下返回0以回退纯Go路径
// 入参: dst 目标行字节切片, src 源四通道像素切片, fullBytes 满字节数
// 返回: int 始终返回0
func packRGBARowSIMD(dst, src []byte, fullBytes int) int {
	return 0
}

// packGrayRowSIMD 在非SIMD或purego构建下返回0以回退纯Go路径
// 入参: dst 目标行字节切片, src 源灰度像素切片, fullBytes 满字节数
// 返回: int 始终返回0
func packGrayRowSIMD(dst, src []byte, fullBytes int) int {
	return 0
}
