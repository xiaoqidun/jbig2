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
	"image/color"
	"math"
	"math/bits"
	"sync"
	"sync/atomic"
)

// 图像尾部安全填充字节数、符号字典块尺寸与临时位图对象池分桶参数
const (
	imageTailPadding        = 7
	symbolDataSlabMinSize   = 4096
	symbolDataSlabMaxSize   = 65536
	symbolHeaderSlabMinSize = 32
	symbolHeaderSlabMaxSize = 256
	imagePoolMinShift       = 8
	imagePoolHalfShift      = 20
	imagePoolMaxShift       = 24
	imagePoolPow2Buckets    = imagePoolHalfShift - imagePoolMinShift + 1
	imagePoolBuckets        = imagePoolPow2Buckets + (imagePoolMaxShift-imagePoolHalfShift)*2
)

// imagePools 按分桶容量复用短命中间位图的对象池数组
var imagePools [imagePoolBuckets]sync.Pool

// symbolSlabPool 复用符号字典64KiB连续像素块的对象池
var symbolSlabPool = sync.Pool{New: func() any { return new([symbolDataSlabMaxSize]byte) }}

// grayByteTable 将每个打包字节展开为8个灰度像素的查找表
var grayByteTable = func() (table [256]uint64) {
	for value := range table {
		pixels := uint64(value)
		pixels = (pixels | pixels<<28) & 0x0000000F0000000F
		pixels = (pixels | pixels<<14) & 0x0003000300030003
		pixels = (pixels | pixels<<7) & 0x0101010101010101
		table[value] = (pixels ^ 0x0101010101010101) * 0xFF
	}
	return
}()

// Image 每像素1位的黑白图像
// 按行存储，每字节从高位到低位排列，0表示白色，1表示黑色，行尾按字节补齐
type Image struct {
	width  int32
	height int32
	stride int32
	data   []byte
}

// PackedBitmap 只读1位打包黑白位图视图
// 按行存储，每字节高位优先（MSB-first，最高位对应每组最左侧像素），每行占用Stride字节
// 行尾超出Width的低位为填充位，有效像素仅位于[0, Width)范围内
// Inverted为false时表示标准1位灰度极性（0为黑色、1为白色）
// Inverted为true时表示JBIG2原生反相极性（0为白色、1为黑色）
// Pix直接引用底层字节切片，调用方不得修改
type PackedBitmap struct {
	Width    int
	Height   int
	Stride   int
	Pix      []byte
	Inverted bool
}

// symbolSlabGroup 记录一组池化64KiB符号像素块及其共享引用计数
type symbolSlabGroup struct {
	refs     atomic.Int32
	slabs    []*[symbolDataSlabMaxSize]byte
	lastUsed int
}

// imageArena 符号字典按需倍增分配Image头与连续像素块的内存池
type imageArena struct {
	headers     []Image
	headerIdx   int
	headerCap   int
	slab        []byte
	slabOffset  int
	slabCap     int
	pooledSlabs []*[symbolDataSlabMaxSize]byte
}

// imageDataSize 校验图像尺寸并计算数据区字节数与行步长
// 入参: width 宽度, height 高度
// 返回: int 字节数, int32 行步长, bool 尺寸是否有效且不溢出
func imageDataSize(width, height int32) (int, int32, bool) {
	if width <= 0 || height <= 0 {
		return 0, 0, false
	}
	stride64 := (int64(width) + 7) >> 3
	if stride64 <= 0 || stride64 > math.MaxInt32 {
		return 0, 0, false
	}
	maxBytes := uint64(math.MaxInt - imageTailPadding)
	if uint64(height) > maxBytes/uint64(stride64) {
		return 0, 0, false
	}
	return int(uint64(stride64) * uint64(height)), int32(stride64), true
}

// NewImage 创建新图像
// 初始像素为白色，尺寸无效或超出支持范围时返回nil
// 入参: width 宽度, height 高度
// 返回: *Image 图像
func NewImage(width, height int32) *Image {
	size, stride, ok := imageDataSize(width, height)
	if !ok {
		return nil
	}
	data := make([]byte, size, size+imageTailPadding)
	return &Image{
		width:  width,
		height: height,
		stride: stride,
		data:   data,
	}
}

// fillOnes 使用64位字批处理将字节切片全部填充为0xFF
// 入参: data 目标字节切片
func fillOnes(data []byte) {
	n := len(data)
	idx := 0
	for ; idx+8 <= n; idx += 8 {
		binary.LittleEndian.PutUint64(data[idx:], ^uint64(0))
	}
	for ; idx < n; idx++ {
		data[idx] = 0xFF
	}
}

// imagePoolBucket 计算所需缓冲区容量对应的对象池分桶索引与桶容量
// 入参: needCap 所需最小容量
// 返回: int 桶索引，超限时返回-1, int 桶容量
func imagePoolBucket(needCap int) (int, int) {
	if needCap <= 1<<imagePoolMinShift {
		return 0, 1 << imagePoolMinShift
	}
	if needCap > 1<<imagePoolMaxShift {
		return -1, 0
	}
	shift := bits.Len(uint(needCap - 1))
	if shift <= imagePoolHalfShift {
		return shift - imagePoolMinShift, 1 << shift
	}
	mid := 3 << (shift - 2)
	base := imagePoolPow2Buckets + (shift-imagePoolHalfShift-1)*2
	if needCap <= mid {
		return base, mid
	}
	return base + 1, 1 << shift
}

// imagePoolPow2Cap 计算不超过对象池上限的向上对齐2的幂次容量
// 入参: needCap 所需最小容量
// 返回: int 对齐后的容量，超限时返回0
func imagePoolPow2Cap(needCap int) int {
	if needCap <= 1<<imagePoolMinShift {
		return 1 << imagePoolMinShift
	}
	if needCap > 1<<imagePoolMaxShift {
		return 0
	}
	return 1 << bits.Len(uint(needCap-1))
}

// acquirePooledImage 从分桶对象池获取已清零且含尾部安全填充的临时位图
// 入参: width 宽度, height 高度
// 返回: *Image 图像
func acquirePooledImage(width, height int32) *Image {
	size, stride, ok := imageDataSize(width, height)
	if !ok {
		return nil
	}
	needCap := size + imageTailPadding
	bucket, capSize := imagePoolBucket(needCap)
	if bucket >= 0 {
		if v := imagePools[bucket].Get(); v != nil {
			img := v.(*Image)
			if cap(img.data) >= needCap {
				clear(img.data[:needCap])
				img.width = width
				img.height = height
				img.stride = stride
				img.data = img.data[:size]
				return img
			}
		}
		return &Image{
			width:  width,
			height: height,
			stride: stride,
			data:   make([]byte, size, capSize),
		}
	}
	return &Image{
		width:  width,
		height: height,
		stride: stride,
		data:   make([]byte, size, needCap),
	}
}

// acquirePooledImageRaw 从分桶对象池获取仅清零尾部安全填充的临时位图，供整块覆写路径复用
// 入参: width 宽度, height 高度
// 返回: *Image 图像
func acquirePooledImageRaw(width, height int32) *Image {
	size, stride, ok := imageDataSize(width, height)
	if !ok {
		return nil
	}
	needCap := size + imageTailPadding
	bucket, capSize := imagePoolBucket(needCap)
	if bucket >= 0 {
		if v := imagePools[bucket].Get(); v != nil {
			img := v.(*Image)
			if cap(img.data) >= needCap {
				clear(img.data[size:needCap])
				img.width = width
				img.height = height
				img.stride = stride
				img.data = img.data[:size]
				return img
			}
		}
		return &Image{
			width:  width,
			height: height,
			stride: stride,
			data:   make([]byte, size, capSize),
		}
	}
	return &Image{
		width:  width,
		height: height,
		stride: stride,
		data:   make([]byte, size, needCap),
	}
}

// reusePooledImage 按尺寸复用已持有的池化位图，容量不足时安全归还并重新获取
// 入参: img 旧池化位图, width 宽度, height 高度
// 返回: *Image 图像
func reusePooledImage(img *Image, width, height int32) *Image {
	size, stride, ok := imageDataSize(width, height)
	if !ok {
		return nil
	}
	needCap := size + imageTailPadding
	if img != nil && cap(img.data) >= needCap {
		clear(img.data[:needCap])
		img.width = width
		img.height = height
		img.stride = stride
		img.data = img.data[:size]
		return img
	}
	releasePooledImage(img)
	return acquirePooledImage(width, height)
}

// releasePooledImage 将临时位图归还至对应的分桶对象池
// 入参: img 池化位图
func releasePooledImage(img *Image) {
	if img == nil {
		return
	}
	c := cap(img.data)
	if c < 1<<imagePoolMinShift || c > 1<<imagePoolMaxShift {
		return
	}
	var bucket int
	if c&(c-1) == 0 {
		shift := bits.TrailingZeros(uint(c))
		if shift <= imagePoolHalfShift {
			bucket = shift - imagePoolMinShift
		} else {
			bucket = imagePoolPow2Buckets + (shift-imagePoolHalfShift-1)*2 + 1
		}
	} else {
		tz := bits.TrailingZeros(uint(c))
		if c>>uint(tz) != 3 || tz < imagePoolHalfShift-1 || tz > imagePoolMaxShift-2 {
			return
		}
		bucket = imagePoolPow2Buckets + (tz-(imagePoolHalfShift-1))*2
	}
	img.width = 0
	img.height = 0
	img.stride = 0
	img.data = img.data[:0]
	imagePools[bucket].Put(img)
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

// composeBytes 组合连续字节
// 入参: dst 目标数据, src 源数据, op 组合操作
func composeBytes(dst, src []byte, op ComposeOp) {
	n := len(src)
	if n == 0 {
		return
	}
	composeAlignedRows(dst, src, n, n, n, 1, op)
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

// composeMaskedColumn 按指定位掩码与组合操作逐行合成单列字节
// 入参: dst 目标首字节切片, src 源首字节切片, dstStride 目标行步长, srcStride 源行步长, height 行数, mask 有效位掩码, op 组合操作
func composeMaskedColumn(dst, src []byte, dstStride, srcStride, height int, mask byte, op ComposeOp) {
	switch op {
	case ComposeOr:
		for r := 0; r < height; r++ {
			dst[r*dstStride] |= src[r*srcStride] & mask
		}
	case ComposeAnd:
		invMask := ^mask
		for r := 0; r < height; r++ {
			dst[r*dstStride] &= (src[r*srcStride] & mask) | invMask
		}
	case ComposeXor:
		for r := 0; r < height; r++ {
			dst[r*dstStride] ^= src[r*srcStride] & mask
		}
	case ComposeXnor:
		for r := 0; r < height; r++ {
			dst[r*dstStride] ^= mask &^ src[r*srcStride]
		}
	case ComposeReplace:
		invMask := ^mask
		for r := 0; r < height; r++ {
			dst[r*dstStride] = (dst[r*dstStride] & invMask) | (src[r*srcStride] & mask)
		}
	}
}

// composeSrcHeadBits 将源单字节内起始位偏移到字节边界的头部比特逐行合成到目标位置
// 入参: dst 目标图像, src 源图像, srcX 源起始横坐标, srcY 源起始纵坐标, dstX 目标起始横坐标, dstY 目标起始纵坐标, headBits 头部有效位数, height 行数, op 组合操作
func composeSrcHeadBits(dst, src *Image, srcX, srcY, dstX, dstY, headBits, height int32, op ComposeOp) {
	srcBit := uint(srcX & 7)
	dstBit := uint(dstX & 7)
	srcStride := int(src.stride)
	dstStride := int(dst.stride)
	srcOff := int(srcY)*srcStride + int(srcX>>3)
	dstOff := int(dstY)*dstStride + int(dstX>>3)
	if dstBit+uint(headBits) <= 8 {
		mask := byte(0xff<<uint(8-headBits)) >> dstBit
		switch op {
		case ComposeOr:
			for range height {
				dst.data[dstOff] |= (src.data[srcOff] << srcBit) >> dstBit
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeAnd:
			invMask := ^mask
			for range height {
				dst.data[dstOff] &= ((src.data[srcOff] << srcBit) >> dstBit) | invMask
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeXor:
			for range height {
				dst.data[dstOff] ^= (src.data[srcOff] << srcBit) >> dstBit
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeXnor:
			for range height {
				dst.data[dstOff] ^= mask &^ ((src.data[srcOff] << srcBit) >> dstBit)
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeReplace:
			invMask := ^mask
			for range height {
				dst.data[dstOff] = (dst.data[dstOff] & invMask) | ((src.data[srcOff] << srcBit) >> dstBit)
				srcOff += srcStride
				dstOff += dstStride
			}
		}
		return
	}
	c1 := 8 - dstBit
	c2 := uint(headBits) - c1
	mask1 := byte((1 << c1) - 1)
	mask2 := byte(0xff << (8 - c2))
	switch op {
	case ComposeOr:
		for range height {
			raw := src.data[srcOff] << srcBit
			dst.data[dstOff] |= raw >> dstBit
			dst.data[dstOff+1] |= raw << c1
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeAnd:
		inv1 := ^mask1
		inv2 := ^mask2
		for range height {
			raw := src.data[srcOff] << srcBit
			dst.data[dstOff] &= (raw >> dstBit) | inv1
			dst.data[dstOff+1] &= (raw << c1) | inv2
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeXor:
		for range height {
			raw := src.data[srcOff] << srcBit
			dst.data[dstOff] ^= raw >> dstBit
			dst.data[dstOff+1] ^= raw << c1
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeXnor:
		for range height {
			raw := src.data[srcOff] << srcBit
			dst.data[dstOff] ^= mask1 &^ (raw >> dstBit)
			dst.data[dstOff+1] ^= mask2 &^ (raw << c1)
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeReplace:
		inv1 := ^mask1
		inv2 := ^mask2
		for range height {
			raw := src.data[srcOff] << srcBit
			dst.data[dstOff] = (dst.data[dstOff] & inv1) | (raw >> dstBit)
			dst.data[dstOff+1] = (dst.data[dstOff+1] & inv2) | (raw << c1)
			srcOff += srcStride
			dstOff += dstStride
		}
	}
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
	bit := (i.data[y*int(i.stride)+(x>>3)] >> uint(7-(x&7))) & 1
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
	bit := (i.data[y*int(i.stride)+(x>>3)] >> uint(7-(x&7))) & 1
	v := uint16(bit) - 1
	return color.RGBA64{R: v, G: v, B: v, A: 0xffff}
}

// Opaque 返回图像是否完全不透明
// 返回: bool 恒返回true
func (i *Image) Opaque() bool {
	return true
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
	start := y * int(i.stride)
	end := start + int(i.stride)
	if end > len(i.data) {
		return nil
	}
	return i.data[start:end:end]
}

// PackedBitmap 返回当前图像的只读1位打包位图视图
// 直接引用底层像素切片，不复制数据，采用JBIG2原生极性（Inverted为true，0为白色、1为黑色）
// 接收者为nil或存储无效时返回零值
// 返回: PackedBitmap 只读打包位图视图
func (i *Image) PackedBitmap() PackedBitmap {
	if i == nil || i.width < 0 || i.height < 0 || i.stride < 0 {
		return PackedBitmap{}
	}
	size := int64(i.stride) * int64(i.height)
	if size > int64(len(i.data)) {
		return PackedBitmap{}
	}
	var pix []byte
	if size > 0 {
		pix = i.data[:size:size]
	}
	return PackedBitmap{
		Width:    int(i.width),
		Height:   int(i.height),
		Stride:   int(i.stride),
		Pix:      pix,
		Inverted: true,
	}
}

// ToGoImage 转换为Go标准库灰度图像
// 返回独立的*image.Gray，位值0转换为白色，位值1转换为黑色，接收者为nil时返回nil
// 返回: image.Image 图像
func (i *Image) ToGoImage() image.Image {
	if i == nil {
		return nil
	}
	img := image.NewGray(image.Rect(0, 0, int(i.width), int(i.height)))
	expandPackedToGray(img, i.data, int(i.width), int(i.height), int(i.stride), true)
	return img
}

// GetPixel 获取像素值
// 坐标越界时返回0
// 入参: x 横坐标, y 纵坐标
// 返回: int 像素值
func (i *Image) GetPixel(x, y int32) int {
	if x < 0 || x >= i.width || y < 0 || y >= i.height {
		return 0
	}
	byteIdx := int(y)*int(i.stride) + int(x>>3)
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
	byteIdx := int(y)*int(i.stride) + int(x>>3)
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
	fillOnes(i.data)
}

// Invert 反转图像像素
func (i *Image) Invert() {
	invertBytes(i.data)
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
	if i != dst && cap(i.data) >= len(i.data)+imageTailPadding && cap(dst.data) >= len(dst.data)+imageTailPadding {
		i.composeClipped64To(dst, startX, int32(srcY0), x+startX, y+int32(srcY0), endX-startX, int32(srcY1-srcY0), op)
		return
	}
	for srcY := int32(srcY0); srcY < int32(srcY1); srcY++ {
		dstY := y + srcY
		srcX := startX
		if x&7 == 0 && srcX&7 == 0 {
			byteCount := int((endX - srcX) >> 3)
			if byteCount > 0 {
				srcIndex := int(srcY)*int(i.stride) + int(srcX>>3)
				dstIndex := int(dstY)*int(dst.stride) + int((x+srcX)>>3)
				composeBytes(
					dst.data[dstIndex:dstIndex+byteCount],
					i.data[srcIndex:srcIndex+byteCount],
					op,
				)
				srcX += int32(byteCount << 3)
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
			dstIndex := int(dstY)*int(dst.stride) + int(dstX>>3)
			dst.data[dstIndex] = composeByte(dst.data[dstIndex], srcBits, mask, op)
			srcX += count
		}
	}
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
	if height <= i.height || i.stride <= 0 || uint64(height) > uint64(math.MaxInt-imageTailPadding)/uint64(i.stride) {
		return
	}
	oldSize := len(i.data)
	newSize := int(i.stride) * int(height)
	needCap := newSize + imageTailPadding
	if needCap > cap(i.data) {
		capacity := needCap
		if cap(i.data) <= math.MaxInt/2 {
			if doubled := cap(i.data) * 2; doubled > capacity {
				capacity = doubled
			}
		}
		if pow2Cap := imagePoolPow2Cap(capacity); pow2Cap > 0 {
			capacity = pow2Cap
		} else if pow2Need := imagePoolPow2Cap(needCap); pow2Need > 0 {
			capacity = pow2Need
		}
		newData := make([]byte, newSize, capacity)
		copy(newData, i.data)
		i.data = newData
	} else {
		i.data = i.data[:newSize]
		clear(i.data[newSize:needCap])
	}
	if defaultPixel {
		fillOnes(i.data[oldSize:newSize])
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
	stride := int(i.stride)
	start := int(h) * stride
	end := start + stride
	srcStart := int(srcH) * stride
	srcEnd := srcStart + stride
	copy(i.data[start:end], i.data[srcStart:srcEnd])
}

// row 获取图像行数据
// 入参: y 纵坐标
// 返回: []byte 行数据
func (i *Image) row(y int32) []byte {
	if uint32(y) >= uint32(i.height) {
		return nil
	}
	stride := int(i.stride)
	start := int(y) * stride
	return i.data[start : start+stride]
}

// composeFastTo 使用64位字快路径将完全落在目标范围内的图像合成到目标位置
// 入参: dst 目标图像, x 横坐标, y 纵坐标, op 组合操作
func (i *Image) composeFastTo(dst *Image, x, y int32, op ComposeOp) {
	shift := uint(x & 7)
	xByte := x >> 3
	if i.width <= 56 {
		i.composeNarrowTo(dst, xByte, y, shift, op)
		return
	}
	if shift == 0 {
		i.composeAlignedTo(dst, xByte, y, op)
		return
	}
	i.composeWideTo(dst, xByte, y, shift, op)
}

// composeAlignedTo 将字节对齐的源图像按SIMD或64位字批量合成到目标图像
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, op 组合操作
func (i *Image) composeAlignedTo(dst *Image, xByte, y int32, op ComposeOp) {
	fullBytes := int(i.width >> 3)
	tailBits := i.width & 7
	dstStride := int(dst.stride)
	srcStride := int(i.stride)
	xByteInt := int(xByte)
	yInt := int(y)
	if fullBytes > 0 {
		composeAlignedRows(dst.data[yInt*dstStride+xByteInt:], i.data, dstStride, srcStride, fullBytes, int(i.height), op)
	}
	if tailBits == 0 {
		return
	}
	tailMask := byte(0xff << uint(8-tailBits))
	composeMaskedColumn(dst.data[yInt*dstStride+xByteInt+fullBytes:], i.data[fullBytes:], dstStride, srcStride, int(i.height), tailMask, op)
}

// composeNarrowTo 按字形宽度与组合操作分派单字节、16位、32位及64位快路径合成宽度不超过56像素的非对齐位图
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, shift 位右移量, op 组合操作
func (i *Image) composeNarrowTo(dst *Image, xByte, y int32, shift uint, op ComposeOp) {
	srcStride := int(i.stride)
	dstStride := int(dst.stride)
	srcOff := 0
	dstOff := int(y)*dstStride + int(xByte)
	lastRow := int(i.height) - 1
	if op == ComposeOr {
		if i.width <= 8 {
			srcMask := byte(0xff << uint(8-i.width))
			srcEnd := lastRow*srcStride + 1
			if uint(i.width)+shift <= 8 {
				dstEnd := (int(y)+lastRow)*dstStride + int(xByte) + 1
				srcBuf := i.data[:srcEnd]
				dstBuf := dst.data[:dstEnd]
				_ = srcBuf[srcEnd-1]
				_ = dstBuf[dstEnd-1]
				if shift == 0 {
					for range i.height {
						dstBuf[dstOff] |= srcBuf[srcOff] & srcMask
						srcOff += srcStride
						dstOff += dstStride
					}
				} else {
					for range i.height {
						dstBuf[dstOff] |= (srcBuf[srcOff] & srcMask) >> shift
						srcOff += srcStride
						dstOff += dstStride
					}
				}
				return
			}
			dstEnd := (int(y)+lastRow)*dstStride + int(xByte) + 2
			srcBuf := i.data[:srcEnd]
			dstBuf := dst.data[:dstEnd]
			_ = srcBuf[srcEnd-1]
			_ = dstBuf[dstEnd-1]
			invShift := 8 - shift
			for range i.height {
				raw := srcBuf[srcOff] & srcMask
				dstBuf[dstOff] |= raw >> shift
				dstBuf[dstOff+1] |= raw << invShift
				srcOff += srcStride
				dstOff += dstStride
			}
			return
		}
		if uint(i.width)+shift <= 16 {
			srcMask := ^uint16(0) << uint(16-i.width)
			srcEnd := lastRow*srcStride + 2
			dstEnd := (int(y)+lastRow)*dstStride + int(xByte) + 2
			srcBuf := i.data[:srcEnd]
			dstBuf := dst.data[:dstEnd]
			_ = srcBuf[srcEnd-1]
			_ = dstBuf[dstEnd-1]
			for range i.height {
				shifted := (binary.BigEndian.Uint16(srcBuf[srcOff:]) & srcMask) >> shift
				d := dstBuf[dstOff : dstOff+2]
				binary.BigEndian.PutUint16(d, binary.BigEndian.Uint16(d)|shifted)
				srcOff += srcStride
				dstOff += dstStride
			}
			return
		}
		if uint(i.width)+shift <= 32 {
			dstEnd := (int(y)+lastRow)*dstStride + int(xByte) + 4
			if i.width <= 16 {
				if dstEnd <= cap(dst.data) {
					srcMask := ^uint32(0) << uint(32-i.width)
					srcEnd := lastRow*srcStride + 2
					srcBuf := i.data[:srcEnd]
					dstBuf := dst.data[:dstEnd]
					_ = srcBuf[srcEnd-1]
					_ = dstBuf[dstEnd-1]
					for range i.height {
						shifted := ((uint32(binary.BigEndian.Uint16(srcBuf[srcOff:])) << 16) & srcMask) >> shift
						d := dstBuf[dstOff : dstOff+4]
						binary.BigEndian.PutUint32(d, binary.BigEndian.Uint32(d)|shifted)
						srcOff += srcStride
						dstOff += dstStride
					}
					return
				}
			} else {
				srcEnd := lastRow*srcStride + 4
				if srcEnd <= cap(i.data) && dstEnd <= cap(dst.data) {
					srcMask := ^uint32(0) << uint(32-i.width)
					srcBuf := i.data[:srcEnd]
					dstBuf := dst.data[:dstEnd]
					_ = srcBuf[srcEnd-1]
					_ = dstBuf[dstEnd-1]
					for range i.height {
						shifted := (binary.BigEndian.Uint32(srcBuf[srcOff:]) & srcMask) >> shift
						d := dstBuf[dstOff : dstOff+4]
						binary.BigEndian.PutUint32(d, binary.BigEndian.Uint32(d)|shifted)
						srcOff += srcStride
						dstOff += dstStride
					}
					return
				}
			}
		}
	}
	srcEnd := lastRow*srcStride + 8
	dstEnd := (int(y)+lastRow)*dstStride + int(xByte) + 8
	if srcEnd > cap(i.data) || dstEnd > cap(dst.data) {
		i.composeUnalignedFallbackTo(dst, xByte, y, shift, op)
		return
	}
	srcMask := ^uint64(0) << uint(64-i.width)
	dstMask := srcMask >> shift
	srcBuf := i.data[:srcEnd]
	dstBuf := dst.data[:dstEnd]
	_ = srcBuf[srcEnd-1]
	_ = dstBuf[dstEnd-1]
	switch op {
	case ComposeOr:
		for range i.height {
			shifted := (binary.BigEndian.Uint64(srcBuf[srcOff:]) & srcMask) >> shift
			d := dstBuf[dstOff : dstOff+8]
			binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)|shifted)
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeAnd:
		invMask := ^dstMask
		for range i.height {
			shifted := (binary.BigEndian.Uint64(srcBuf[srcOff:]) & srcMask) >> shift
			d := dstBuf[dstOff : dstOff+8]
			binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)&(shifted|invMask))
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeXor:
		for range i.height {
			shifted := (binary.BigEndian.Uint64(srcBuf[srcOff:]) & srcMask) >> shift
			d := dstBuf[dstOff : dstOff+8]
			binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)^shifted)
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeXnor:
		for range i.height {
			shifted := (binary.BigEndian.Uint64(srcBuf[srcOff:]) & srcMask) >> shift
			d := dstBuf[dstOff : dstOff+8]
			binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)^(dstMask&^shifted))
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeReplace:
		invMask := ^dstMask
		for range i.height {
			shifted := (binary.BigEndian.Uint64(srcBuf[srcOff:]) & srcMask) >> shift
			d := dstBuf[dstOff : dstOff+8]
			binary.BigEndian.PutUint64(d, (binary.BigEndian.Uint64(d)&invMask)|shifted)
			srcOff += srcStride
			dstOff += dstStride
		}
	}
}

// composeWideTo 优先通过SIMD跨字节移位合成宽于56像素的非对齐位图，不支持时回退64位滚动移位
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, shift 位右移量, op 组合操作
func (i *Image) composeWideTo(dst *Image, xByte, y int32, shift uint, op ComposeOp) {
	if composeWideSIMD(dst.data[int(y)*int(dst.stride)+int(xByte):], i.data, int(dst.stride), int(i.stride), int(i.width), int(i.height), shift, op) {
		return
	}
	i.composeWideGoTo(dst, xByte, y, shift, op)
}

// composeWideGoTo 使用纯Go 64位滚动移位合成宽于56像素的非对齐位图
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, shift 位右移量, op 组合操作
func (i *Image) composeWideGoTo(dst *Image, xByte, y int32, shift uint, op ComposeOp) {
	if cap(i.data) < len(i.data)+imageTailPadding || cap(dst.data) < len(dst.data)+imageTailPadding {
		i.composeUnalignedFallbackTo(dst, xByte, y, shift, op)
		return
	}
	srcStride := int(i.stride)
	dstStride := int(dst.stride)
	loopBytes := int((i.width >> 6) << 3)
	remBits := i.width & 63
	invShift := 64 - shift
	firstMask := ^uint64(0) >> shift
	var remMask, tailWordMask uint64
	if remBits != 0 {
		remMask = ^uint64(0) << uint(64-remBits)
	}
	ovBits := int32(shift) + remBits - 64
	var ovMask byte
	if ovBits > 0 {
		ovMask = byte(0xff << uint(8-ovBits))
	} else if remBits != 0 {
		tailWordMask = ^uint64(0) << uint(64-int32(shift)-remBits)
	}
	carryMask := byte(0xff << uint(8-shift))
	srcEnd := len(i.data) + imageTailPadding
	dstEnd := len(dst.data) + imageTailPadding
	srcBuf := i.data[:srcEnd]
	dstBuf := dst.data[:dstEnd]
	srcOff := 0
	dstOff := int(y)*dstStride + int(xByte)
	switch op {
	case ComposeOr:
		for range i.height {
			src := srcBuf[srcOff:]
			dstRow := dstBuf[dstOff:]
			var carry uint64
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				word := binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])|carry|(word>>shift))
				carry = word << invShift
			}
			if remBits == 0 {
				dstRow[loopBytes] |= byte(carry >> 56)
			} else {
				word := binary.BigEndian.Uint64(src[loopBytes:]) & remMask
				binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])|carry|(word>>shift))
				if ovBits > 0 {
					dstRow[loopBytes+8] |= byte((word << invShift) >> 56)
				}
			}
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeAnd:
		invFirstMask := ^firstMask
		invCarryMask := ^carryMask
		invTailWordMask := ^tailWordMask
		invOvMask := ^ovMask
		if loopBytes == 0 {
			for range i.height {
				src := srcBuf[srcOff:]
				dstRow := dstBuf[dstOff:]
				word := binary.BigEndian.Uint64(src) & remMask
				if ovBits > 0 {
					binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)&((word>>shift)|invFirstMask))
					dstRow[8] &= byte((word<<invShift)>>56) | invOvMask
				} else {
					dstMask := remMask >> shift
					binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)&((word>>shift)|^dstMask))
				}
				srcOff += srcStride
				dstOff += dstStride
			}
			return
		}
		for range i.height {
			src := srcBuf[srcOff:]
			dstRow := dstBuf[dstOff:]
			word := binary.BigEndian.Uint64(src)
			binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)&((word>>shift)|invFirstMask))
			carry := word << invShift
			for byteIndex := 8; byteIndex < loopBytes; byteIndex += 8 {
				word = binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])&(carry|(word>>shift)))
				carry = word << invShift
			}
			if remBits == 0 {
				dstRow[loopBytes] &= byte(carry>>56) | invCarryMask
			} else {
				word = binary.BigEndian.Uint64(src[loopBytes:]) & remMask
				if ovBits > 0 {
					binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])&(carry|(word>>shift)))
					dstRow[loopBytes+8] &= byte((word<<invShift)>>56) | invOvMask
				} else {
					binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])&(carry|(word>>shift)|invTailWordMask))
				}
			}
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeXor:
		for range i.height {
			src := srcBuf[srcOff:]
			dstRow := dstBuf[dstOff:]
			var carry uint64
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				word := binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])^carry^(word>>shift))
				carry = word << invShift
			}
			if remBits == 0 {
				dstRow[loopBytes] ^= byte(carry >> 56)
			} else {
				word := binary.BigEndian.Uint64(src[loopBytes:]) & remMask
				binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])^carry^(word>>shift))
				if ovBits > 0 {
					dstRow[loopBytes+8] ^= byte((word << invShift) >> 56)
				}
			}
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeXnor:
		if loopBytes == 0 {
			for range i.height {
				src := srcBuf[srcOff:]
				dstRow := dstBuf[dstOff:]
				word := binary.BigEndian.Uint64(src) & remMask
				if ovBits > 0 {
					binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^(firstMask&^(word>>shift)))
					dstRow[8] ^= ovMask &^ byte((word<<invShift)>>56)
				} else {
					dstMask := remMask >> shift
					binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^(dstMask&^(word>>shift)))
				}
				srcOff += srcStride
				dstOff += dstStride
			}
			return
		}
		for range i.height {
			src := srcBuf[srcOff:]
			dstRow := dstBuf[dstOff:]
			word := binary.BigEndian.Uint64(src)
			binary.BigEndian.PutUint64(dstRow, binary.BigEndian.Uint64(dstRow)^(firstMask&^(word>>shift)))
			carry := word << invShift
			for byteIndex := 8; byteIndex < loopBytes; byteIndex += 8 {
				word = binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], ^(binary.BigEndian.Uint64(dstRow[byteIndex:]) ^ (carry | (word >> shift))))
				carry = word << invShift
			}
			if remBits == 0 {
				dstRow[loopBytes] ^= carryMask &^ byte(carry>>56)
			} else {
				word = binary.BigEndian.Uint64(src[loopBytes:]) & remMask
				if ovBits > 0 {
					binary.BigEndian.PutUint64(dstRow[loopBytes:], ^(binary.BigEndian.Uint64(dstRow[loopBytes:]) ^ (carry | (word >> shift))))
					dstRow[loopBytes+8] ^= ovMask &^ byte((word<<invShift)>>56)
				} else {
					binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])^(tailWordMask&^(carry|(word>>shift))))
				}
			}
			srcOff += srcStride
			dstOff += dstStride
		}
	case ComposeReplace:
		invFirstMask := ^firstMask
		invTailWordMask := ^tailWordMask
		if loopBytes == 0 {
			for range i.height {
				src := srcBuf[srcOff:]
				dstRow := dstBuf[dstOff:]
				word := binary.BigEndian.Uint64(src) & remMask
				if ovBits > 0 {
					binary.BigEndian.PutUint64(dstRow, (binary.BigEndian.Uint64(dstRow)&invFirstMask)|(word>>shift))
					dstRow[8] = (dstRow[8] &^ ovMask) | byte((word<<invShift)>>56)
				} else {
					dstMask := remMask >> shift
					binary.BigEndian.PutUint64(dstRow, (binary.BigEndian.Uint64(dstRow)&^dstMask)|(word>>shift))
				}
				srcOff += srcStride
				dstOff += dstStride
			}
			return
		}
		for range i.height {
			src := srcBuf[srcOff:]
			dstRow := dstBuf[dstOff:]
			word := binary.BigEndian.Uint64(src)
			binary.BigEndian.PutUint64(dstRow, (binary.BigEndian.Uint64(dstRow)&invFirstMask)|(word>>shift))
			carry := word << invShift
			for byteIndex := 8; byteIndex < loopBytes; byteIndex += 8 {
				word = binary.BigEndian.Uint64(src[byteIndex:])
				binary.BigEndian.PutUint64(dstRow[byteIndex:], carry|(word>>shift))
				carry = word << invShift
			}
			if remBits == 0 {
				dstRow[loopBytes] = (dstRow[loopBytes] &^ carryMask) | byte(carry>>56)
			} else {
				word = binary.BigEndian.Uint64(src[loopBytes:]) & remMask
				if ovBits > 0 {
					binary.BigEndian.PutUint64(dstRow[loopBytes:], carry|(word>>shift))
					dstRow[loopBytes+8] = (dstRow[loopBytes+8] &^ ovMask) | byte((word<<invShift)>>56)
				} else {
					binary.BigEndian.PutUint64(dstRow[loopBytes:], (binary.BigEndian.Uint64(dstRow[loopBytes:])&invTailWordMask)|carry|(word>>shift))
				}
			}
			srcOff += srcStride
			dstOff += dstStride
		}
	}
}

// composeClipped64To 使用64位移位合成核心将裁剪后的矩形区域合成到目标图像
// 入参: dst 目标图像, srcX 源起始横坐标, srcY 源起始纵坐标, dstX 目标起始横坐标, dstY 目标起始纵坐标, width 有效宽度, height 有效高度, op 组合操作
func (i *Image) composeClipped64To(dst *Image, srcX, srcY, dstX, dstY, width, height int32, op ComposeOp) {
	srcBit := uint(srcX & 7)
	dstBit := uint(dstX & 7)
	srcStride := int(i.stride)
	dstStride := int(dst.stride)
	srcBuf := i.data[:len(i.data)+imageTailPadding]
	dstBuf := dst.data[:len(dst.data)+imageTailPadding]
	if width <= 56 {
		srcMask := ^uint64(0) << uint(64-width)
		dstMask := srcMask >> dstBit
		srcOff := int(srcY)*srcStride + int(srcX>>3)
		dstOff := int(dstY)*dstStride + int(dstX>>3)
		switch op {
		case ComposeOr:
			for range height {
				shifted := ((binary.BigEndian.Uint64(srcBuf[srcOff:]) << srcBit) & srcMask) >> dstBit
				d := dstBuf[dstOff : dstOff+8]
				binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)|shifted)
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeAnd:
			invMask := ^dstMask
			for range height {
				shifted := ((binary.BigEndian.Uint64(srcBuf[srcOff:]) << srcBit) & srcMask) >> dstBit
				d := dstBuf[dstOff : dstOff+8]
				binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)&(shifted|invMask))
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeXor:
			for range height {
				shifted := ((binary.BigEndian.Uint64(srcBuf[srcOff:]) << srcBit) & srcMask) >> dstBit
				d := dstBuf[dstOff : dstOff+8]
				binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)^shifted)
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeXnor:
			for range height {
				shifted := ((binary.BigEndian.Uint64(srcBuf[srcOff:]) << srcBit) & srcMask) >> dstBit
				d := dstBuf[dstOff : dstOff+8]
				binary.BigEndian.PutUint64(d, binary.BigEndian.Uint64(d)^(dstMask&^shifted))
				srcOff += srcStride
				dstOff += dstStride
			}
		case ComposeReplace:
			invMask := ^dstMask
			for range height {
				shifted := ((binary.BigEndian.Uint64(srcBuf[srcOff:]) << srcBit) & srcMask) >> dstBit
				d := dstBuf[dstOff : dstOff+8]
				binary.BigEndian.PutUint64(d, (binary.BigEndian.Uint64(d)&invMask)|shifted)
				srcOff += srcStride
				dstOff += dstStride
			}
		}
		return
	}
	var headBits int32
	var headMask byte
	if dstBit != 0 {
		headBits = int32(8 - dstBit)
		headMask = byte((1 << uint(headBits)) - 1)
	}
	alignedSrcX := srcX + headBits
	alignedDstX := dstX + headBits
	alignedW := width - headBits
	sByte := int(alignedSrcX >> 3)
	sShift := uint(alignedSrcX & 7)
	dByte := int(alignedDstX >> 3)
	dstHeadByte := int(dstX >> 3)
	if sShift == 0 {
		fullBytes := int(alignedW >> 3)
		tailBits := alignedW & 7
		if headBits > 0 {
			composeMaskedColumn(dst.data[int(dstY)*dstStride+dstHeadByte:], i.data[int(srcY)*srcStride+int(srcX>>3):], dstStride, srcStride, int(height), headMask, op)
		}
		if fullBytes > 0 {
			composeAlignedRows(dst.data[int(dstY)*dstStride+dByte:], i.data[int(srcY)*srcStride+sByte:], dstStride, srcStride, fullBytes, int(height), op)
		}
		if tailBits > 0 {
			tailMask := byte(0xff << uint(8-tailBits))
			composeMaskedColumn(dst.data[int(dstY)*dstStride+dByte+fullBytes:], i.data[int(srcY)*srcStride+sByte+fullBytes:], dstStride, srcStride, int(height), tailMask, op)
		}
		return
	}
	if hasWideSIMD() {
		srcHeadBits := int32((8 - srcBit) & 7)
		remW := width - srcHeadBits
		if (srcHeadBits == 0 && remW > 56) || remW >= 128 {
			relSrcX := srcX + srcHeadBits
			relDstX := dstX + srcHeadBits
			relShift := uint(relDstX & 7)
			srcSub := i.data[int(srcY)*srcStride+int(relSrcX>>3):]
			dstSub := dst.data[int(dstY)*dstStride+int(relDstX>>3):]
			srcRowBytes := int((remW + 7) >> 3)
			dstRowBytes := int((int32(relShift) + remW + 7) >> 3)
			srcNeed := (int(height)-1)*srcStride + srcRowBytes
			dstNeed := (int(height)-1)*dstStride + dstRowBytes
			if len(srcSub) >= srcNeed && len(dstSub) >= dstNeed && !bytesOverlap(dstSub[:dstNeed], srcSub[:srcNeed]) {
				if srcHeadBits > 0 {
					composeSrcHeadBits(dst, i, srcX, srcY, dstX, dstY, srcHeadBits, height, op)
				}
				if composeWideSIMD(dstSub, srcSub, dstStride, srcStride, int(remW), int(height), relShift, op) {
					return
				}
			}
		}
	}
	invShift := 64 - sShift
	loopBytes := int((alignedW >> 6) << 3)
	remBits := alignedW & 63
	var remMask uint64
	if remBits != 0 {
		remMask = ^uint64(0) << uint(64-remBits)
	}
	invRemMask := ^remMask
	needNextTail := int32(sShift)+remBits > 64
	switch op {
	case ComposeOr:
		for r := int32(0); r < height; r++ {
			curSrcY := srcY + r
			curDstY := dstY + r
			if headBits > 0 {
				dstIdx := int(curDstY)*dstStride + dstHeadByte
				dst.data[dstIdx] = composeByte(dst.data[dstIdx], i.readBits(srcX, curSrcY, headBits), headMask, ComposeOr)
			}
			src := srcBuf[int(curSrcY)*srcStride+sByte:]
			dstRow := dstBuf[int(curDstY)*dstStride+dByte:]
			cur := binary.BigEndian.Uint64(src)
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				next := binary.BigEndian.Uint64(src[byteIndex+8:])
				word := (cur << sShift) | (next >> invShift)
				cur = next
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])|word)
			}
			if remBits != 0 {
				var word uint64
				if needNextTail {
					word = ((cur << sShift) | (binary.BigEndian.Uint64(src[loopBytes+8:]) >> invShift)) & remMask
				} else {
					word = (cur << sShift) & remMask
				}
				binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])|word)
			}
		}
	case ComposeAnd:
		for r := int32(0); r < height; r++ {
			curSrcY := srcY + r
			curDstY := dstY + r
			if headBits > 0 {
				dstIdx := int(curDstY)*dstStride + dstHeadByte
				dst.data[dstIdx] = composeByte(dst.data[dstIdx], i.readBits(srcX, curSrcY, headBits), headMask, ComposeAnd)
			}
			src := srcBuf[int(curSrcY)*srcStride+sByte:]
			dstRow := dstBuf[int(curDstY)*dstStride+dByte:]
			cur := binary.BigEndian.Uint64(src)
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				next := binary.BigEndian.Uint64(src[byteIndex+8:])
				word := (cur << sShift) | (next >> invShift)
				cur = next
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])&word)
			}
			if remBits != 0 {
				var word uint64
				if needNextTail {
					word = ((cur << sShift) | (binary.BigEndian.Uint64(src[loopBytes+8:]) >> invShift)) & remMask
				} else {
					word = (cur << sShift) & remMask
				}
				binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])&(word|invRemMask))
			}
		}
	case ComposeXor:
		for r := int32(0); r < height; r++ {
			curSrcY := srcY + r
			curDstY := dstY + r
			if headBits > 0 {
				dstIdx := int(curDstY)*dstStride + dstHeadByte
				dst.data[dstIdx] = composeByte(dst.data[dstIdx], i.readBits(srcX, curSrcY, headBits), headMask, ComposeXor)
			}
			src := srcBuf[int(curSrcY)*srcStride+sByte:]
			dstRow := dstBuf[int(curDstY)*dstStride+dByte:]
			cur := binary.BigEndian.Uint64(src)
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				next := binary.BigEndian.Uint64(src[byteIndex+8:])
				word := (cur << sShift) | (next >> invShift)
				cur = next
				binary.BigEndian.PutUint64(dstRow[byteIndex:], binary.BigEndian.Uint64(dstRow[byteIndex:])^word)
			}
			if remBits != 0 {
				var word uint64
				if needNextTail {
					word = ((cur << sShift) | (binary.BigEndian.Uint64(src[loopBytes+8:]) >> invShift)) & remMask
				} else {
					word = (cur << sShift) & remMask
				}
				binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])^word)
			}
		}
	case ComposeXnor:
		for r := int32(0); r < height; r++ {
			curSrcY := srcY + r
			curDstY := dstY + r
			if headBits > 0 {
				dstIdx := int(curDstY)*dstStride + dstHeadByte
				dst.data[dstIdx] = composeByte(dst.data[dstIdx], i.readBits(srcX, curSrcY, headBits), headMask, ComposeXnor)
			}
			src := srcBuf[int(curSrcY)*srcStride+sByte:]
			dstRow := dstBuf[int(curDstY)*dstStride+dByte:]
			cur := binary.BigEndian.Uint64(src)
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				next := binary.BigEndian.Uint64(src[byteIndex+8:])
				word := (cur << sShift) | (next >> invShift)
				cur = next
				binary.BigEndian.PutUint64(dstRow[byteIndex:], ^(binary.BigEndian.Uint64(dstRow[byteIndex:]) ^ word))
			}
			if remBits != 0 {
				var word uint64
				if needNextTail {
					word = ((cur << sShift) | (binary.BigEndian.Uint64(src[loopBytes+8:]) >> invShift)) & remMask
				} else {
					word = (cur << sShift) & remMask
				}
				binary.BigEndian.PutUint64(dstRow[loopBytes:], binary.BigEndian.Uint64(dstRow[loopBytes:])^(remMask&^word))
			}
		}
	case ComposeReplace:
		for r := int32(0); r < height; r++ {
			curSrcY := srcY + r
			curDstY := dstY + r
			if headBits > 0 {
				dstIdx := int(curDstY)*dstStride + dstHeadByte
				dst.data[dstIdx] = composeByte(dst.data[dstIdx], i.readBits(srcX, curSrcY, headBits), headMask, ComposeReplace)
			}
			src := srcBuf[int(curSrcY)*srcStride+sByte:]
			dstRow := dstBuf[int(curDstY)*dstStride+dByte:]
			cur := binary.BigEndian.Uint64(src)
			for byteIndex := 0; byteIndex < loopBytes; byteIndex += 8 {
				next := binary.BigEndian.Uint64(src[byteIndex+8:])
				word := (cur << sShift) | (next >> invShift)
				cur = next
				binary.BigEndian.PutUint64(dstRow[byteIndex:], word)
			}
			if remBits != 0 {
				var word uint64
				if needNextTail {
					word = ((cur << sShift) | (binary.BigEndian.Uint64(src[loopBytes+8:]) >> invShift)) & remMask
				} else {
					word = (cur << sShift) & remMask
				}
				binary.BigEndian.PutUint64(dstRow[loopBytes:], (binary.BigEndian.Uint64(dstRow[loopBytes:])&invRemMask)|word)
			}
		}
	}
}

// composeUnalignedFallbackTo 无尾部安全填充时按逐位段合成非对齐图像
// 入参: dst 目标图像, xByte 目标字节横偏移, y 目标纵坐标, shift 位右移量, op 组合操作
func (i *Image) composeUnalignedFallbackTo(dst *Image, xByte, y int32, shift uint, op ComposeOp) {
	x := (xByte << 3) | int32(shift)
	dstStride := int(dst.stride)
	for srcY := int32(0); srcY < i.height; srcY++ {
		dstY := y + srcY
		for srcX := int32(0); srcX < i.width; {
			dstX := x + srcX
			count := int32(8 - (dstX & 7))
			if remaining := i.width - srcX; count > remaining {
				count = remaining
			}
			bitShift := uint(8 - (dstX & 7) - count)
			mask := byte((uint16(1<<count) - 1) << bitShift)
			srcBits := i.readBits(srcX, srcY, count) << bitShift
			dstIndex := int(dstY)*dstStride + int(dstX>>3)
			dst.data[dstIndex] = composeByte(dst.data[dstIndex], srcBits, mask, op)
			srcX += count
		}
	}
}

// readBits 读取同一行内最多8位
// 入参: x 横坐标, y 纵坐标, count 位数
// 返回: byte 位数据
func (i *Image) readBits(x, y, count int32) byte {
	index := int(y)*int(i.stride) + int(x>>3)
	shift := x & 7
	bits := uint16(i.data[index]) << 8
	if shift+count > 8 {
		bits |= uint16(i.data[index+1])
	}
	return byte(bits >> uint(16-shift-count))
}

// ColorModel 获取标准库颜色模型
// 返回: color.Model 灰度颜色模型
func (b PackedBitmap) ColorModel() color.Model {
	return color.GrayModel
}

// Bounds 获取标准库图像边界
// 图像原点为0，尺寸非正时返回空边界
// 返回: image.Rectangle 图像边界
func (b PackedBitmap) Bounds() image.Rectangle {
	if b.Width <= 0 || b.Height <= 0 {
		return image.Rectangle{}
	}
	return image.Rect(0, 0, b.Width, b.Height)
}

// At 获取标准库像素颜色
// 依据Inverted解释位值黑白极性，坐标越界或数据不足时返回零值灰度颜色
// 入参: x 横坐标, y 纵坐标
// 返回: color.Color 像素颜色
func (b PackedBitmap) At(x, y int) color.Color {
	return b.GrayAt(x, y)
}

// GrayAt 获取标准库灰度像素颜色
// Inverted为false时位值0为黑色、1为白色，Inverted为true时位值0为白色、1为黑色
// 坐标越界或数据不足时返回零值灰度颜色
// 入参: x 横坐标, y 纵坐标
// 返回: color.Gray 灰度像素颜色
func (b PackedBitmap) GrayAt(x, y int) color.Gray {
	if x < 0 || y < 0 || x >= b.Width || y >= b.Height || b.Stride <= 0 {
		return color.Gray{}
	}
	idx := y*b.Stride + (x >> 3)
	if idx >= len(b.Pix) {
		return color.Gray{}
	}
	bit := (b.Pix[idx] >> uint(7-(x&7))) & 1
	if b.Inverted {
		return color.Gray{Y: bit - 1}
	}
	return color.Gray{Y: -bit}
}

// RGBA64At 获取标准库16位RGBA像素颜色
// Inverted为false时位值0为黑色、1为白色，Inverted为true时位值0为白色、1为黑色
// 坐标越界或数据不足时返回零值颜色
// 入参: x 横坐标, y 纵坐标
// 返回: color.RGBA64 像素颜色
func (b PackedBitmap) RGBA64At(x, y int) color.RGBA64 {
	if x < 0 || y < 0 || x >= b.Width || y >= b.Height || b.Stride <= 0 {
		return color.RGBA64{}
	}
	idx := y*b.Stride + (x >> 3)
	if idx >= len(b.Pix) {
		return color.RGBA64{}
	}
	bit := uint16((b.Pix[idx] >> uint(7-(x&7))) & 1)
	var v uint16
	if b.Inverted {
		v = bit - 1
	} else {
		v = -bit
	}
	return color.RGBA64{R: v, G: v, B: v, A: 0xffff}
}

// Opaque 返回图像是否完全不透明
// 返回: bool 恒返回true
func (b PackedBitmap) Opaque() bool {
	return true
}

// Row 获取指定行的1位打包只读切片
// 返回长度和容量均为Stride的内部切片，不复制数据，行号越界或存储无效时返回nil
// 入参: y 纵坐标
// 返回: []byte 行数据切片
func (b PackedBitmap) Row(y int) []byte {
	if y < 0 || y >= b.Height || b.Stride <= 0 {
		return nil
	}
	start := y * b.Stride
	end := start + b.Stride
	if end > len(b.Pix) {
		return nil
	}
	return b.Pix[start:end:end]
}

// ToGoImage 展开为独立的Go标准库8位灰度图像
// 依据Inverted解释位值黑白极性，尺寸或存储无效时返回nil
// 返回: *image.Gray 灰度图像
func (b PackedBitmap) ToGoImage() *image.Gray {
	if b.Width <= 0 || b.Height <= 0 || b.Stride < (b.Width+7)/8 || int64(b.Stride)*int64(b.Height) > int64(len(b.Pix)) {
		return nil
	}
	img := image.NewGray(image.Rect(0, 0, b.Width, b.Height))
	expandPackedToGray(img, b.Pix, b.Width, b.Height, b.Stride, b.Inverted)
	return img
}

// Packed1Bit 返回1位打包位图的只读底层像素切片、行步长与反相极性标志
// 尺寸或存储无效时返回nil、0和false；调用方不得修改返回切片
// 返回: []byte 像素字节切片, int 行字节步长, bool 是否为JBIG2反相极性
func (b PackedBitmap) Packed1Bit() ([]byte, int, bool) {
	if b.Width <= 0 || b.Height <= 0 || b.Stride < (b.Width-1)/8+1 || b.Height > len(b.Pix)/b.Stride {
		return nil, 0, false
	}
	size := b.Stride * b.Height
	return b.Pix[:size:size], b.Stride, b.Inverted
}

// retain 递增符号像素块组的共享引用计数
func (g *symbolSlabGroup) retain() {
	if g != nil {
		g.refs.Add(1)
	}
}

// release 递减符号像素块组引用计数，归零时清零并归还全部64KiB像素块至对象池
func (g *symbolSlabGroup) release() {
	if g == nil || g.refs.Add(-1) != 0 {
		return
	}
	last := len(g.slabs) - 1
	for idx, slab := range g.slabs {
		if slab == nil {
			continue
		}
		if idx == last && g.lastUsed > 0 && g.lastUsed < symbolDataSlabMaxSize {
			clear(slab[:g.lastUsed])
		} else {
			clear(slab[:])
		}
		symbolSlabPool.Put(slab)
		g.slabs[idx] = nil
	}
	g.slabs = nil
	g.lastUsed = 0
}

// hint 按预期符号数量设置首批Image头切片容量，避免小字典过度预分配
// 入参: expectedSyms 预期新符号数量
func (a *imageArena) hint(expectedSyms uint32) {
	if expectedSyms > 0 && expectedSyms < symbolHeaderSlabMinSize && a.headers == nil {
		a.headerCap = int(expectedSyms)
	}
}

// detachSlabGroup 移交当前内存池中借出的全部64KiB像素块所有权供符号字典管理
// 返回: *symbolSlabGroup 像素块组，无池化块时返回nil
func (a *imageArena) detachSlabGroup() *symbolSlabGroup {
	if len(a.pooledSlabs) == 0 {
		return nil
	}
	g := &symbolSlabGroup{
		slabs:    a.pooledSlabs,
		lastUsed: a.slabOffset,
	}
	g.refs.Store(1)
	a.pooledSlabs = nil
	a.slab = nil
	a.slabOffset = 0
	return g
}

// release 在符号字典未成功导出时清零并归还内存池持有的全部64KiB像素块
func (a *imageArena) release() {
	if len(a.pooledSlabs) == 0 {
		return
	}
	last := len(a.pooledSlabs) - 1
	for idx, slab := range a.pooledSlabs {
		if slab == nil {
			continue
		}
		if idx == last && a.slabOffset > 0 && a.slabOffset < symbolDataSlabMaxSize {
			clear(slab[:a.slabOffset])
		} else {
			clear(slab[:])
		}
		symbolSlabPool.Put(slab)
		a.pooledSlabs[idx] = nil
	}
	a.pooledSlabs = nil
	a.slab = nil
	a.slabOffset = 0
}

// alloc 从按需倍增的连续块分配已清零且含尾部安全填充的图像
// 入参: width 宽度, height 高度
// 返回: *Image 图像
func (a *imageArena) alloc(width, height int32) *Image {
	size, stride, ok := imageDataSize(width, height)
	if !ok {
		return nil
	}
	need := size + imageTailPadding
	var data []byte
	if need > symbolDataSlabMaxSize {
		data = make([]byte, size, need)
	} else {
		if len(a.slab)-a.slabOffset < need {
			nextCap := a.slabCap << 1
			if nextCap == 0 {
				nextCap = symbolDataSlabMinSize
			}
			if nextCap < need {
				nextCap = 1 << bits.Len(uint(need-1))
			}
			if nextCap >= symbolDataSlabMaxSize {
				nextCap = symbolDataSlabMaxSize
				slabPtr := symbolSlabPool.Get().(*[symbolDataSlabMaxSize]byte)
				a.slab = slabPtr[:]
				a.pooledSlabs = append(a.pooledSlabs, slabPtr)
			} else {
				a.slab = make([]byte, nextCap)
			}
			a.slabCap = nextCap
			a.slabOffset = 0
		}
		start := a.slabOffset
		data = a.slab[start : start+size : start+need]
		a.slabOffset = start + need
	}
	if a.headerIdx >= len(a.headers) {
		nextHeaders := a.headerCap << 1
		if a.headers == nil && a.headerCap > 0 {
			nextHeaders = a.headerCap
		} else if nextHeaders == 0 {
			nextHeaders = symbolHeaderSlabMinSize
		}
		if nextHeaders > symbolHeaderSlabMaxSize {
			nextHeaders = symbolHeaderSlabMaxSize
		}
		a.headers = make([]Image, nextHeaders)
		a.headerCap = nextHeaders
		a.headerIdx = 0
	}
	img := &a.headers[a.headerIdx]
	a.headerIdx++
	img.width = width
	img.height = height
	img.stride = stride
	img.data = data
	return img
}
