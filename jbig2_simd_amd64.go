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

//go:build amd64 && !purego

package jbig2

import "image"

// hasAVX2 标记当前处理器与操作系统是否同时支持AVX2指令集
var hasAVX2 = cpuHasAVX2()

// cpuHasAVX2 通过CPUID与XGETBV检测当前环境是否支持AVX2指令集
// 返回: bool 是否支持AVX2
func cpuHasAVX2() bool

// expandPackedToGrayAVX2 使用AVX2指令按4字节到32字节批量展开打包位图
// 入参: dst 目标首地址, dstStride 目标行步长, src 源首地址, srcStride 源行步长, fullBytes 每行有效满字节数, height 行数, inverted 是否反相极性
//
//go:noescape
func expandPackedToGrayAVX2(dst *byte, dstStride int, src *byte, srcStride int, fullBytes int, height int, inverted bool)

// invertBytesAVX2 使用AVX2 256位向量对连续字节切片按位取反
// 入参: dst 目标首地址, n 字节长度
//
//go:noescape
func invertBytesAVX2(dst *byte, n int)

// composeAlignedAVX2 使用AVX2 256位向量按行执行对齐字节区域位运算组合
// 入参: dst 目标首地址, dstStride 目标行步长, src 源首地址, srcStride 源行步长, fullBytes 每行字节数, height 行数, op 组合操作编号
//
//go:noescape
func composeAlignedAVX2(dst *byte, dstStride int, src *byte, srcStride int, fullBytes int, height int, op int)

// composeWideAVX2 使用AVX2 256位向量跨字节移位按行执行非对齐宽位图区域合成
// 入参: dst 目标首地址, dstStride 目标行步长, src 源首地址, srcStride 源行步长, midBytes 中间完整字节数, height 行数, shift 位右移量, tailBits 尾字节有效位数, op 组合操作编号
//
//go:noescape
func composeWideAVX2(dst *byte, dstStride int, src *byte, srcStride int, midBytes int, height int, shift int, tailBits int, op int)

// binarizeGrayRowAVX2 使用AVX2按32像素批量二值化单行8位灰度数据
// 入参: dst 目标打包字节首地址, src 源灰度像素首地址, fullBytes 输出字节数(须为4的倍数), threshold 灰度阈值
//
//go:noescape
func binarizeGrayRowAVX2(dst *byte, src *byte, fullBytes int, threshold byte)

// binarizeRGBARowAVX2 使用AVX2按8像素批量二值化单行RGBA或NRGBA全不透明/全透明像素
// 遇到半透明像素时提前返回已输出的字节数
// 入参: dst 目标打包字节首地址, src 源像素首地址, fullBytes 最多输出字节数, threshS 等价定点亮度阈值
// 返回: int 已处理的输出字节数
//
//go:noescape
func binarizeRGBARowAVX2(dst *byte, src *byte, fullBytes int, threshS uint32) int

// packRGBARowAVX2 使用AVX2按8像素批量检验并打包完全不透明黑白RGBA或NRGBA像素
// 遇到非黑白像素时提前返回已输出的字节数
// 入参: dst 目标打包字节首地址, src 源像素首地址, fullBytes 最多输出字节数
// 返回: int 已处理的输出字节数
//
//go:noescape
func packRGBARowAVX2(dst *byte, src *byte, fullBytes int) int

// packGrayRowAVX2 使用AVX2按32像素批量检验并打包黑白8位灰度像素
// 遇到非0或255像素时提前返回已输出的字节数
// 入参: dst 目标打包字节首地址, src 源灰度像素首地址, fullBytes 输出字节数(须为4的倍数)
// 返回: int 已处理的输出字节数
//
//go:noescape
func packGrayRowAVX2(dst *byte, src *byte, fullBytes int) int

// expandPackedToGray 将1位打包位图按极性展开到目标8位灰度图像
// 入参: dst 目标灰度图像, pix 打包像素切片, width 宽度, height 高度, stride 行字节数, inverted 是否为0白1黑反相极性
func expandPackedToGray(dst *image.Gray, pix []byte, width, height, stride int, inverted bool) {
	if width <= 0 || height <= 0 {
		return
	}
	fullBytes := width >> 3
	if hasAVX2 && fullBytes >= 4 && stride >= fullBytes && dst.Stride >= fullBytes<<3 &&
		len(pix) >= (height-1)*stride+fullBytes && len(dst.Pix) >= (height-1)*dst.Stride+(fullBytes<<3) {
		vecBytes := fullBytes &^ 3
		expandPackedToGrayAVX2(&dst.Pix[0], dst.Stride, &pix[0], stride, vecBytes, height, inverted)
		if vecBytes == fullBytes && width&7 == 0 {
			return
		}
		expandPackedToGrayTail(dst, pix, width, height, stride, vecBytes, inverted)
		return
	}
	expandPackedToGrayGo(dst, pix, width, height, stride, inverted)
}

// invertBytes 对字节切片按位取反，支持AVX2时自动走向量快路径
// 入参: data 目标字节切片
func invertBytes(data []byte) {
	if hasAVX2 && len(data) >= 32 {
		invertBytesAVX2(&data[0], len(data))
		return
	}
	invertBytesGo(data)
}

// composeAlignedRows 按行组合字节对齐的连续位图区域，支持AVX2时自动走向量快路径
// 入参: dst 目标数据, src 源数据, dstStride 目标行步长, srcStride 源行步长, fullBytes 每行字节数, height 行数, op 组合操作
func composeAlignedRows(dst, src []byte, dstStride, srcStride, fullBytes, height int, op ComposeOp) {
	if fullBytes <= 0 || height <= 0 {
		return
	}
	if hasAVX2 && fullBytes >= 32 && dstStride >= fullBytes && srcStride >= fullBytes {
		dstNeed := (height-1)*dstStride + fullBytes
		srcNeed := (height-1)*srcStride + fullBytes
		if len(dst) >= dstNeed && len(src) >= srcNeed && !bytesOverlap(dst[:dstNeed], src[:srcNeed]) {
			composeAlignedAVX2(&dst[0], dstStride, &src[0], srcStride, fullBytes, height, int(op))
			return
		}
	}
	composeAlignedRowsGo(dst, src, dstStride, srcStride, fullBytes, height, op)
}

// hasWideSIMD 返回当前运行环境是否启用非对齐宽位图SIMD加速路径
// 返回: bool 是否可用
func hasWideSIMD() bool {
	return hasAVX2
}

// composeWideSIMD 优先通过AVX2按行合成宽于56像素的非对齐位图区域
// 入参: dst 目标数据, src 源数据, dstStride 目标行步长, srcStride 源行步长, width 像素宽度, height 行数, shift 位右移量, op 组合操作
// 返回: bool 是否已由SIMD路径完成合成
func composeWideSIMD(dst, src []byte, dstStride, srcStride, width, height int, shift uint, op ComposeOp) bool {
	if !hasAVX2 || width <= 56 || height <= 0 || shift == 0 || shift >= 8 {
		return false
	}
	srcRowBytes := (width + 7) >> 3
	dstRowBytes := (int(shift) + width + 7) >> 3
	if srcStride < srcRowBytes || dstStride < dstRowBytes {
		return false
	}
	srcNeed := (height-1)*srcStride + srcRowBytes
	dstNeed := (height-1)*dstStride + dstRowBytes
	if len(src) < srcNeed || len(dst) < dstNeed || bytesOverlap(dst[:dstNeed], src[:srcNeed]) {
		return false
	}
	totalEndBytes := (int(shift) + width) >> 3
	midBytes := totalEndBytes - 1
	tailBits := (int(shift) + width) & 7
	composeWideAVX2(&dst[0], dstStride, &src[0], srcStride, midBytes, height, int(shift), tailBits, int(op))
	return true
}

// binarizeGrayRowSIMD 使用AVX2对单行灰度像素执行32像素批量二值化，返回已写入的打包字节数
// 入参: dst 目标行字节切片, src 源灰度像素切片, fullBytes 满字节数, threshold 灰度阈值
// 返回: int 已写入字节数
func binarizeGrayRowSIMD(dst, src []byte, fullBytes int, threshold uint8) int {
	if !hasAVX2 || fullBytes < 4 || len(dst) < fullBytes || len(src) < fullBytes<<3 {
		return 0
	}
	vecBytes := fullBytes &^ 3
	binarizeGrayRowAVX2(&dst[0], &src[0], vecBytes, threshold)
	return vecBytes
}

// binarizeRGBARowSIMD 使用AVX2对单行RGBA或NRGBA像素执行8像素批量二值化，遇到半透明像素时返回已写入字节数
// 入参: dst 目标行字节切片, src 源四通道像素切片, fullBytes 满字节数, threshS 等价定点亮度阈值
// 返回: int 已写入字节数
func binarizeRGBARowSIMD(dst, src []byte, fullBytes int, threshS uint32) int {
	if !hasAVX2 || fullBytes <= 0 || len(dst) < fullBytes || len(src) < fullBytes<<5 {
		return 0
	}
	return binarizeRGBARowAVX2(&dst[0], &src[0], fullBytes, threshS)
}

// packRGBARowSIMD 使用AVX2对单行RGBA或NRGBA像素执行8像素批量黑白校验与打包，返回已写入字节数
// 入参: dst 目标行字节切片, src 源四通道像素切片, fullBytes 满字节数
// 返回: int 已写入字节数
func packRGBARowSIMD(dst, src []byte, fullBytes int) int {
	if !hasAVX2 || fullBytes <= 0 || len(dst) < fullBytes || len(src) < fullBytes<<5 {
		return 0
	}
	return packRGBARowAVX2(&dst[0], &src[0], fullBytes)
}

// packGrayRowSIMD 使用AVX2对单行8位灰度像素执行32像素批量黑白校验与打包，返回已写入字节数
// 入参: dst 目标行字节切片, src 源灰度像素切片, fullBytes 满字节数
// 返回: int 已写入字节数
func packGrayRowSIMD(dst, src []byte, fullBytes int) int {
	if !hasAVX2 || fullBytes < 4 || len(dst) < fullBytes || len(src) < fullBytes<<3 {
		return 0
	}
	vecBytes := fullBytes &^ 3
	return packGrayRowAVX2(&dst[0], &src[0], vecBytes)
}
