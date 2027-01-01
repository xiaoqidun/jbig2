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

// Package jbig2 高性能、纯 Go 语言实现的 JBIG2 图像编解码库
package jbig2

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"strings"
	"sync"
)

// ErrColorPage 页面包含彩色数据，无法表示为1位打包黑白位图
var ErrColorPage = errors.New("color page is not 1-bit binary")

// jbig2Signature JBIG2文件签名
var jbig2Signature = []byte{0x97, 0x4A, 0x42, 0x32, 0x0D, 0x0A, 0x1A, 0x0A}

// Decoder JBIG2解码器
type Decoder struct {
	doc       *Document
	pageIndex uint32
	workers   int
}

// pageDecodeJob 多页并发解码工作项
type pageDecodeJob struct {
	index int
	slot  chan pageDecodeResult
}

// bytesSliceCapture 捕获bytes.Reader.WriteTo直出的底层切片
type bytesSliceCapture struct {
	data  []byte
	calls int
}

// ParseGlobals 预解析全局段数据并返回可并发复用的全局段集合
// 预先完成全局符号字典、模式字典与自定义霍夫曼表的解码，空数据时返回空集合
// 入参: data 全局段数据
// 返回: *Globals 预解析的全局段集合, error 错误信息
func ParseGlobals(data []byte) (*Globals, error) {
	return ParseGlobalsWithOptions(data, nil)
}

// ParseGlobalsWithOptions 按指定选项预解析全局段数据并返回可并发复用的全局段集合
// 预先完成全局符号字典、模式字典与自定义霍夫曼表的解码，空数据时返回空集合
// 入参: data 全局段数据, opts 解码选项，为nil时使用默认配置
// 返回: *Globals 预解析的全局段集合, error 错误信息
func ParseGlobalsWithOptions(data []byte, opts *DecodeOptions) (*Globals, error) {
	ctx, limits := normalizeDecodeOptions(opts)
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if uint64(len(data)) > limits.MaxInputBytes {
		return nil, &LimitError{Resource: "global input bytes", Limit: limits.MaxInputBytes, Required: uint64(len(data))}
	}
	if len(data) == 0 {
		return &Globals{}, nil
	}
	littleEndian := len(data) >= 4 && data[0] != 0 && data[1] == 0 && data[2] == 0 && data[3] == 0
	globalStream := NewBitStream(data, 0)
	globalStream.SetLittleEndian(littleEndian)
	budget := newDecodeBudget(limits)
	gdoc := &Document{
		stream:       globalStream,
		segmentIndex: make(map[uint32]*Segment),
		ctx:          ctx,
		budget:       budget,
	}
	if err := gdoc.decodeGlobalSegments(); err != nil {
		for _, s := range gdoc.segmentList {
			releaseSegmentPooledContexts(s)
		}
		return nil, err
	}
	return &Globals{
		segmentList:  gdoc.segmentList,
		segmentIndex: gdoc.segmentIndex,
		memBytes:     budget.usedMemory,
		inputBytes:   uint64(len(data)),
		hasData:      true,
	}, nil
}

// NewDecoder 创建解码器
// 创建时读取r的全部数据，不关闭r，页面在调用Decode、DecodeNative、DecodePacked或DecodeAll时解码
// 入参: r 读取器
// 返回: *Decoder 解码器, error 错误信息
func NewDecoder(r io.Reader) (*Decoder, error) {
	return newDecoder(r, nil, nil, false, nil, false)
}

// NewDecoderWithOptions 按指定选项创建解码器
// 创建时在资源限制与Context约束内读取r的全部数据，不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithOptions(r io.Reader, opts *DecodeOptions) (*Decoder, error) {
	return newDecoder(r, nil, nil, false, opts, false)
}

// NewDecoderWithGlobals 创建带全局段的解码器
// 创建时读取r的全部数据并解析全局段，不关闭r
// r可提供完整文件或不含文件头的嵌入段数据，不需要全局段时globals可为nil
// 直接引用globals，不复制全局段数据
// 入参: r 读取器, globals 全局段数据
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithGlobals(r io.Reader, globals []byte) (*Decoder, error) {
	return newDecoder(r, globals, nil, true, nil, false)
}

// NewDecoderWithGlobalsAndOptions 按指定选项创建带全局段的解码器
// 创建时在资源限制与Context约束内读取r的全部数据并解析全局段，不关闭r
// 直接引用globals，不复制全局段数据
// 入参: r 读取器, globals 全局段数据, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithGlobalsAndOptions(r io.Reader, globals []byte, opts *DecodeOptions) (*Decoder, error) {
	return newDecoder(r, globals, nil, true, opts, false)
}

// NewDecoderWithParsedGlobals 使用预解析全局段创建解码器
// 创建时读取r的全部数据，不关闭r，多个并发解码器可安全共享同一globals实例
// 入参: r 读取器, globals 预解析全局段集合，可为nil
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithParsedGlobals(r io.Reader, globals *Globals) (*Decoder, error) {
	return newDecoder(r, nil, globals, true, nil, false)
}

// NewDecoderWithParsedGlobalsAndOptions 按指定选项使用预解析全局段创建解码器
// 创建时在资源限制与Context约束内读取r的全部数据，不关闭r，多个并发解码器可安全共享同一globals实例
// 入参: r 读取器, globals 预解析全局段集合，可为nil, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithParsedGlobalsAndOptions(r io.Reader, globals *Globals, opts *DecodeOptions) (*Decoder, error) {
	return newDecoder(r, nil, globals, true, opts, false)
}

// NewDecoderBytes 从字节切片零拷贝创建解码器
// 直接引用data，不复制输入数据，解码完成前调用方不得修改data
// 入参: data JBIG2数据切片
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderBytes(data []byte) (*Decoder, error) {
	return newDecoderBytes(data, nil, nil, false, nil)
}

// NewDecoderBytesWithOptions 按指定选项从字节切片零拷贝创建解码器
// 直接引用data，不复制输入数据，解码完成前调用方不得修改data
// 入参: data JBIG2数据切片, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderBytesWithOptions(data []byte, opts *DecodeOptions) (*Decoder, error) {
	return newDecoderBytes(data, nil, nil, false, opts)
}

// NewDecoderBytesWithGlobals 从字节切片零拷贝创建带全局段的解码器
// data可为完整文件或不含文件头的嵌入段数据，直接引用data与globals，不复制输入数据
// 入参: data JBIG2数据切片, globals 全局段数据
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderBytesWithGlobals(data, globals []byte) (*Decoder, error) {
	return newDecoderBytes(data, globals, nil, true, nil)
}

// NewDecoderBytesWithGlobalsAndOptions 按指定选项从字节切片零拷贝创建带全局段的解码器
// data可为完整文件或不含文件头的嵌入段数据，直接引用data与globals，不复制输入数据
// 入参: data JBIG2数据切片, globals 全局段数据, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderBytesWithGlobalsAndOptions(data, globals []byte, opts *DecodeOptions) (*Decoder, error) {
	return newDecoderBytes(data, globals, nil, true, opts)
}

// NewDecoderBytesWithParsedGlobals 从字节切片零拷贝并使用预解析全局段创建解码器
// 直接引用data，不复制输入数据，多个并发解码器可安全共享同一globals实例
// 入参: data JBIG2数据切片, globals 预解析全局段集合，可为nil
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderBytesWithParsedGlobals(data []byte, globals *Globals) (*Decoder, error) {
	return newDecoderBytes(data, nil, globals, true, nil)
}

// NewDecoderBytesWithParsedGlobalsAndOptions 按指定选项从字节切片零拷贝并使用预解析全局段创建解码器
// 直接引用data，不复制输入数据，多个并发解码器可安全共享同一globals实例
// 入参: data JBIG2数据切片, globals 预解析全局段集合，可为nil, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderBytesWithParsedGlobalsAndOptions(data []byte, globals *Globals, opts *DecodeOptions) (*Decoder, error) {
	return newDecoderBytes(data, nil, globals, true, opts)
}

// Decode 解码JBIG2数据包含的第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，读取r的全部数据且不关闭r
// 入参: r 读取器
// 返回: image.Image 图像, error 错误信息
func Decode(r io.Reader) (image.Image, error) {
	return DecodeWithOptions(r, nil)
}

// DecodeContext 在Context约束内解码JBIG2数据包含的第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，读取r的全部数据且不关闭r
// 入参: ctx Context, r 读取器
// 返回: image.Image 图像, error 错误信息
func DecodeContext(ctx context.Context, r io.Reader) (image.Image, error) {
	return DecodeWithOptions(r, &DecodeOptions{Context: ctx})
}

// DecodeWithOptions 按指定选项解码JBIG2数据包含的第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，在资源限制与Context约束内读取r且不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: image.Image 图像, error 错误信息
func DecodeWithOptions(r io.Reader, opts *DecodeOptions) (image.Image, error) {
	dec, err := newDecoder(r, nil, nil, false, opts, true)
	if err != nil {
		return nil, err
	}
	return dec.Decode()
}

// DecodeBytes 零拷贝直读字节切片并解码第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 入参: data JBIG2数据切片
// 返回: image.Image 图像, error 错误信息
func DecodeBytes(data []byte) (image.Image, error) {
	return DecodeBytesWithOptions(data, nil)
}

// DecodeBytesContext 在Context约束内零拷贝直读字节切片并解码第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 入参: ctx Context, data JBIG2数据切片
// 返回: image.Image 图像, error 错误信息
func DecodeBytesContext(ctx context.Context, data []byte) (image.Image, error) {
	return DecodeBytesWithOptions(data, &DecodeOptions{Context: ctx})
}

// DecodeBytesWithOptions 按指定选项零拷贝直读字节切片并解码第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 入参: data JBIG2数据切片, opts 解码选项，为nil时使用默认配置
// 返回: image.Image 图像, error 错误信息
func DecodeBytesWithOptions(data []byte, opts *DecodeOptions) (image.Image, error) {
	dec, err := newDecoderBytes(data, nil, nil, false, opts)
	if err != nil {
		return nil, err
	}
	return dec.Decode()
}

// DecodeNative 解码JBIG2数据包含的第一页为原生格式
// 黑白页面直接返回1位打包*Image，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，读取r的全部数据且不关闭r
// 入参: r 读取器
// 返回: image.Image 图像, error 错误信息
func DecodeNative(r io.Reader) (image.Image, error) {
	return DecodeNativeWithOptions(r, nil)
}

// DecodeNativeWithOptions 按指定选项解码JBIG2数据包含的第一页为原生格式
// 黑白页面直接返回1位打包*Image，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，在资源限制与Context约束内读取r且不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: image.Image 图像, error 错误信息
func DecodeNativeWithOptions(r io.Reader, opts *DecodeOptions) (image.Image, error) {
	dec, err := newDecoder(r, nil, nil, false, opts, true)
	if err != nil {
		return nil, err
	}
	return dec.DecodeNative()
}

// DecodePacked 解码JBIG2数据包含的第一页并直接返回只读1位打包黑白位图视图
// 黑白页面零拷贝返回1位打包视图（Inverted为true，0为白色、1为黑色），彩色页面返回ErrColorPage，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，读取r的全部数据且不关闭r
// 入参: r 读取器
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func DecodePacked(r io.Reader) (PackedBitmap, error) {
	return DecodePackedWithOptions(r, nil)
}

// DecodePackedContext 在Context约束内解码JBIG2第一页并直接返回只读1位打包黑白位图视图
// 黑白页面零拷贝返回1位打包视图（Inverted为true，0为白色、1为黑色），彩色页面返回ErrColorPage，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，读取r的全部数据且不关闭r
// 入参: ctx Context, r 读取器
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func DecodePackedContext(ctx context.Context, r io.Reader) (PackedBitmap, error) {
	return DecodePackedWithOptions(r, &DecodeOptions{Context: ctx})
}

// DecodePackedWithOptions 按指定选项解码JBIG2第一页并直接返回只读1位打包黑白位图视图
// 黑白页面零拷贝返回1位打包视图（Inverted为true，0为白色、1为黑色），彩色页面返回ErrColorPage，无页面时返回io.EOF
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，在资源限制与Context约束内读取r且不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func DecodePackedWithOptions(r io.Reader, opts *DecodeOptions) (PackedBitmap, error) {
	dec, err := newDecoder(r, nil, nil, false, opts, true)
	if err != nil {
		return PackedBitmap{}, err
	}
	return dec.DecodePacked()
}

// DecodePackedBytes 零拷贝直读字节切片并解码第一页为只读1位打包黑白位图视图
// 黑白页面返回1位打包视图（Inverted为true，0为白色、1为黑色），彩色页面返回ErrColorPage，无页面时返回io.EOF
// 入参: data JBIG2数据切片
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func DecodePackedBytes(data []byte) (PackedBitmap, error) {
	return DecodePackedBytesWithOptions(data, nil)
}

// DecodePackedBytesContext 在Context约束内零拷贝直读字节切片并解码第一页为只读1位打包黑白位图视图
// 黑白页面返回1位打包视图（Inverted为true，0为白色、1为黑色），彩色页面返回ErrColorPage，无页面时返回io.EOF
// 入参: ctx Context, data JBIG2数据切片
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func DecodePackedBytesContext(ctx context.Context, data []byte) (PackedBitmap, error) {
	return DecodePackedBytesWithOptions(data, &DecodeOptions{Context: ctx})
}

// DecodePackedBytesWithOptions 按指定选项零拷贝直读字节切片并解码第一页为只读1位打包黑白位图视图
// 黑白页面返回1位打包视图（Inverted为true，0为白色、1为黑色），彩色页面返回ErrColorPage，无页面时返回io.EOF
// 入参: data JBIG2数据切片, opts 解码选项，为nil时使用默认配置
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func DecodePackedBytesWithOptions(data []byte, opts *DecodeOptions) (PackedBitmap, error) {
	dec, err := newDecoderBytes(data, nil, nil, false, opts)
	if err != nil {
		return PackedBitmap{}, err
	}
	return dec.DecodePacked()
}

// DecodeConfig 获取JBIG2首页配置
// 黑白页面使用color.GrayModel，彩色页面使用color.NRGBA64Model
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，页面头未指定高度时使用已解析的页面高度，读取r的全部数据且不关闭r
// 入参: r 读取器
// 返回: image.Config 图像配置, error 错误信息
func DecodeConfig(r io.Reader) (image.Config, error) {
	return DecodeConfigWithOptions(r, nil)
}

// DecodeConfigWithOptions 按指定选项获取JBIG2首页配置
// 黑白页面使用color.GrayModel，彩色页面使用color.NRGBA64Model
// 传入*bytes.Reader或*bytes.Buffer时采用零拷贝直读，页面头未指定高度时使用已解析的页面高度，在资源限制与Context约束内读取r且不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: image.Config 图像配置, error 错误信息
func DecodeConfigWithOptions(r io.Reader, opts *DecodeOptions) (image.Config, error) {
	dec, err := newDecoder(r, nil, nil, false, opts, true)
	if err != nil {
		return image.Config{}, err
	}
	return decodeConfig(dec)
}

// DecodeConfigBytes 零拷贝直读字节切片并获取JBIG2首页配置
// 黑白页面使用color.GrayModel，彩色页面使用color.NRGBA64Model
// 入参: data JBIG2数据切片
// 返回: image.Config 图像配置, error 错误信息
func DecodeConfigBytes(data []byte) (image.Config, error) {
	return DecodeConfigBytesWithOptions(data, nil)
}

// DecodeConfigBytesWithOptions 按指定选项零拷贝直读字节切片并获取JBIG2首页配置
// 黑白页面使用color.GrayModel，彩色页面使用color.NRGBA64Model
// 入参: data JBIG2数据切片, opts 解码选项，为nil时使用默认配置
// 返回: image.Config 图像配置, error 错误信息
func DecodeConfigBytesWithOptions(data []byte, opts *DecodeOptions) (image.Config, error) {
	dec, err := newDecoderBytes(data, nil, nil, false, opts)
	if err != nil {
		return image.Config{}, err
	}
	return decodeConfig(dec)
}

// init 向image包注册JBIG2解码器
func init() {
	image.RegisterFormat("jbig2", "\x97\x4A\x42\x32\x0D\x0A\x1A\x0A", Decode, DecodeConfig)
}

// newDecoder 从读取器创建解码器并按需识别嵌入数据
// 入参: r 读取器, globals 全局段数据, parsedGlobals 预解析全局段, embedded 是否允许嵌入数据, opts 解码选项, borrow 是否允许零拷贝借用只读切片
// 返回: *Decoder 解码器, error 错误信息
func newDecoder(r io.Reader, globals []byte, parsedGlobals *Globals, embedded bool, opts *DecodeOptions, borrow bool) (*Decoder, error) {
	ctx, limits := normalizeDecodeOptions(opts)
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	globalBytes := uint64(len(globals))
	if parsedGlobals != nil {
		globalBytes = parsedGlobals.inputBytes
	}
	if globalBytes > limits.MaxInputBytes {
		return nil, &LimitError{Resource: "global input bytes", Limit: limits.MaxInputBytes, Required: globalBytes}
	}
	budget := newDecodeBudget(limits)
	if parsedGlobals != nil && parsedGlobals.memBytes > 0 {
		if err := budget.reserveMemory(parsedGlobals.memBytes); err != nil {
			return nil, err
		}
	}
	data, err := readDecoderData(ctx, r, limits, borrow)
	if err != nil {
		return nil, err
	}
	return buildDecoder(ctx, budget, data, globals, parsedGlobals, embedded, resolveDecodeWorkers(opts))
}

// newDecoderBytes 从字节切片零拷贝创建解码器并按需识别嵌入数据
// 入参: data 数据切片, globals 全局段数据, parsedGlobals 预解析全局段, embedded 是否允许嵌入数据, opts 解码选项
// 返回: *Decoder 解码器, error 错误信息
func newDecoderBytes(data, globals []byte, parsedGlobals *Globals, embedded bool, opts *DecodeOptions) (*Decoder, error) {
	ctx, limits := normalizeDecodeOptions(opts)
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	globalBytes := uint64(len(globals))
	if parsedGlobals != nil {
		globalBytes = parsedGlobals.inputBytes
	}
	if globalBytes > limits.MaxInputBytes {
		return nil, &LimitError{Resource: "global input bytes", Limit: limits.MaxInputBytes, Required: globalBytes}
	}
	budget := newDecodeBudget(limits)
	if parsedGlobals != nil && parsedGlobals.memBytes > 0 {
		if err := budget.reserveMemory(parsedGlobals.memBytes); err != nil {
			return nil, err
		}
	}
	if uint64(len(data)) > limits.MaxInputBytes {
		return nil, &LimitError{Resource: "input bytes", Limit: limits.MaxInputBytes, Required: uint64(len(data))}
	}
	normalized, err := normalizeDecoderData(ctx, data, limits)
	if err != nil {
		return nil, err
	}
	return buildDecoder(ctx, budget, normalized, globals, parsedGlobals, embedded, resolveDecodeWorkers(opts))
}

// buildDecoder 探测配置并初始化解码器与文档状态
// 入参: ctx Context, budget 内存预算, data 规范化数据, globals 全局段数据, parsedGlobals 预解析全局段, embedded 是否允许嵌入数据, workers 并发核数配置
// 返回: *Decoder 解码器, error 错误信息
func buildDecoder(ctx context.Context, budget *decodeBudget, data, globals []byte, parsedGlobals *Globals, embedded bool, workers int) (*Decoder, error) {
	hasGlobals := len(globals) > 0 || (parsedGlobals != nil && parsedGlobals.hasData)
	var knownPages uint32
	if len(data) >= 13 && bytes.HasPrefix(data, jbig2Signature) && (data[8]&0x02) == 0 {
		knownPages = readUint32(data[9:13], false)
	}
	probedData, randomAccess, littleEndian, orgMode, grouped := probeConfigs(data)
	if probedData == nil {
		if embedded && (hasGlobals || validEmbeddedHeader(data)) {
			randomAccess = false
			littleEndian = false
			orgMode = 0
			grouped = false
			if hasGlobals && len(data) >= 4 {
				if data[0] != 0 && data[1] == 0 && data[2] == 0 && data[3] == 0 {
					littleEndian = true
				}
			}
		} else {
			return nil, errors.New("no valid jbig2 configuration found")
		}
	} else {
		data = probedData
	}
	var doc *Document
	if parsedGlobals != nil && parsedGlobals.hasData {
		doc = NewDocument(data, nil, randomAccess, littleEndian)
		doc.OrgMode = orgMode
		doc.Grouped = grouped
		doc.knownPageCount = knownPages
		doc.ctx = ctx
		doc.budget = budget
		doc.workers = workers
		doc.globalContext = parsedGlobals.attachDocument(ctx, budget)
		return &Decoder{doc: doc, pageIndex: 0, workers: workers}, nil
	}
	doc = NewDocument(data, globals, randomAccess, littleEndian)
	doc.OrgMode = orgMode
	doc.Grouped = grouped
	doc.knownPageCount = knownPages
	doc.ctx = ctx
	doc.budget = budget
	doc.workers = workers
	if doc.globalContext != nil {
		doc.globalContext.ctx = ctx
		doc.globalContext.budget = doc.budget
	}
	if err := doc.parseGlobalSegments(); err != nil {
		return nil, err
	}
	return &Decoder{doc: doc, pageIndex: 0, workers: workers}, nil
}

// validEmbeddedHeader 检查无全局段嵌入数据的首个大端段头
// 入参: data 嵌入数据
// 返回: bool 是否具有有效段头
func validEmbeddedHeader(data []byte) bool {
	if len(data) < 11 || bytes.HasPrefix(data, jbig2Signature) || data[5]>>5 == 5 || data[5]>>5 == 6 {
		return false
	}
	doc := NewDocument(data, nil, false, false)
	var segment Segment
	if doc.ParseSegmentHeader(&segment) != ResultSuccess || segment.Number == ^uint32(0) {
		return false
	}
	switch segment.Flags.Type {
	case 0, 4, 6, 7, 16, 20, 22, 23, 36, 38, 39, 40, 42, 43, 48, 49, 50, 51, 52, 53, 54, 62:
	default:
		return false
	}
	if segment.DataLength == ^uint32(0) {
		return segment.Flags.Type == 38 || segment.Flags.Type == 39
	}
	return segment.DataLength <= doc.stream.GetByteLeft()
}

// readDecoderData 读取解码数据并按读取器类型启用零拷贝或精确单次分配优化
// 入参: ctx Context, r 读取器, limits 资源限制, borrow 是否允许零拷贝借用底层只读切片
// 返回: []byte 数据, error 错误信息
func readDecoderData(ctx context.Context, r io.Reader, limits Limits, borrow bool) ([]byte, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	var data []byte
	var err error
	switch src := r.(type) {
	case *bytes.Reader:
		if borrow {
			data, err = borrowBytesReader(src, limits.MaxInputBytes)
		} else {
			data, err = readExactReader(src, src.Len(), limits.MaxInputBytes)
		}
	case *bytes.Buffer:
		if borrow {
			data, err = borrowBytesBuffer(src, limits.MaxInputBytes)
		} else {
			n := src.Len()
			if uint64(n) > limits.MaxInputBytes {
				return nil, &LimitError{Resource: "input bytes", Limit: limits.MaxInputBytes, Required: uint64(n)}
			}
			if n > 0 {
				data = make([]byte, n)
				copy(data, src.Next(n))
			}
		}
	case *strings.Reader:
		data, err = readExactReader(src, src.Len(), limits.MaxInputBytes)
	default:
		data, err = readAllLimited(ctx, r, limits.MaxInputBytes, "input bytes")
	}
	if err != nil {
		return nil, err
	}
	return normalizeDecoderData(ctx, data, limits)
}

// borrowBytesReader 零拷贝获取bytes.Reader未读底层切片并将读取位置推进至末尾
// 入参: r 字节读取器, limit 最大输入字节数
// 返回: []byte 底层切片, error 错误信息
func borrowBytesReader(r *bytes.Reader, limit uint64) ([]byte, error) {
	n := r.Len()
	if uint64(n) > limit {
		return nil, &LimitError{Resource: "input bytes", Limit: limit, Required: uint64(n)}
	}
	if n <= 0 {
		return nil, nil
	}
	var capture bytesSliceCapture
	if _, err := r.WriteTo(&capture); err != nil {
		return nil, err
	}
	return capture.data, nil
}

// borrowBytesBuffer 零拷贝获取bytes.Buffer未读底层切片并将读取位置推进至末尾
// 入参: b 字节缓冲, limit 最大输入字节数
// 返回: []byte 底层切片, error 错误信息
func borrowBytesBuffer(b *bytes.Buffer, limit uint64) ([]byte, error) {
	n := b.Len()
	if uint64(n) > limit {
		return nil, &LimitError{Resource: "input bytes", Limit: limit, Required: uint64(n)}
	}
	if n <= 0 {
		return nil, nil
	}
	return b.Next(n), nil
}

// readExactReader 按已知剩余长度执行单次精确分配读取
// 入参: r 读取器, n 已知剩余字节数, limit 最大输入字节数
// 返回: []byte 数据切片, error 错误信息
func readExactReader(r io.Reader, n int, limit uint64) ([]byte, error) {
	if uint64(n) > limit {
		return nil, &LimitError{Resource: "input bytes", Limit: limit, Required: uint64(n)}
	}
	if n <= 0 {
		return nil, nil
	}
	out := make([]byte, n)
	readN, err := io.ReadFull(r, out)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	return out[:readN], nil
}

// normalizeDecoderData 解压CWS封装并定位其中的JBIG2数据，其他输入保持不变
// 入参: ctx Context, data 数据, limits 资源限制
// 返回: []byte 数据, error 错误信息
func normalizeDecoderData(ctx context.Context, data []byte, limits Limits) ([]byte, error) {
	if len(data) <= 8 || data[0] != 'C' || data[1] != 'W' || data[2] != 'S' {
		return data, nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(data[8:]))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	decompressed, err := readAllLimited(ctx, zr, limits.MaxDecompressedBytes, "decompressed bytes")
	if err != nil {
		return nil, err
	}
	data = skipSWFHeader(decompressed)
	if idx := bytes.Index(data, jbig2Signature); idx != -1 {
		data = data[idx:]
	}
	return data, nil
}

// skipSWFHeader 跳过SWF帧头及无关标签，定位图像标签中的数据
// 入参: data 数据
// 返回: []byte 数据
func skipSWFHeader(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	nbits := int(data[0] >> 3)
	rectBits := 5 + nbits*4
	rectBytes := (rectBits + 7) / 8
	startOffset := rectBytes + 4
	if len(data) <= startOffset {
		return data
	}
	data = data[startOffset:]
	for len(data) >= 2 {
		tagCodeAndLen := int(readUint16(data, true))
		tagCode := tagCodeAndLen >> 6
		tagLen := tagCodeAndLen & 0x3F
		headerLen := 2
		if tagLen == 0x3F {
			if len(data) < 6 {
				break
			}
			tagLen = int(readUint32(data[2:], true))
			headerLen = 6
		}
		if tagCode == 0 {
			break
		}
		if tagCode == 6 || tagCode == 21 || tagCode == 35 || tagCode == 90 {
			skipBytes := 2
			if tagCode == 35 || tagCode == 90 {
				skipBytes = 6
			}
			payloadOffset := headerLen + skipBytes
			if len(data) > payloadOffset {
				return data[payloadOffset:]
			}
		}
		if tagLen < 0 || tagLen > len(data)-headerLen {
			break
		}
		data = data[headerLen+tagLen:]
	}
	return data
}

// decodeConfig 从解码器中提取首页图像配置
// 入参: dec 解码器
// 返回: image.Config 图像配置, error 错误信息
func decodeConfig(dec *Decoder) (image.Config, error) {
	if cfg, ok, err := dec.doc.peekFirstPageConfig(); ok {
		return cfg, err
	}
	buildConfig := func() image.Config {
		info := dec.doc.pageInfoList[0]
		height := info.Height
		if height == 0xFFFFFFFF {
			height = uint32(dec.doc.page.Height())
		}
		var model color.Model = color.GrayModel
		if dec.doc.colorPage != nil {
			model = color.NRGBA64Model
		}
		return image.Config{
			ColorModel: model,
			Width:      int(info.Width),
			Height:     int(height),
		}
	}
	for {
		if err := checkContext(dec.doc.ctx); err != nil {
			return image.Config{}, err
		}
		if len(dec.doc.pageInfoList) > 0 {
			cfg := buildConfig()
			if cfg.Height > 0 || !dec.doc.inPage {
				return cfg, nil
			}
		}
		res := dec.doc.DecodeSequential()
		if res == ResultEndReached {
			if len(dec.doc.pageInfoList) > 0 {
				return buildConfig(), nil
			}
			break
		}
		if res == ResultFailure {
			if dec.doc.err != nil {
				return image.Config{}, dec.doc.err
			}
			return image.Config{}, errors.New("decoding failed while looking for config")
		}
	}
	return image.Config{}, errors.New("page information not found")
}

// probeConfigs 识别JBIG2文件头并取得段数据及组织方式
// 入参: data 数据
// 返回: probed 探测后的数据, randomAccess 是否随机访问, littleEndian 是否小端序, orgMode 组织模式, grouped 是否分组
func probeConfigs(data []byte) (probed []byte, randomAccess bool, littleEndian bool, orgMode int, grouped bool) {
	if len(data) < 9 || !bytes.HasPrefix(data, jbig2Signature) {
		return nil, false, false, 0, false
	}
	offset := 9
	if (data[8] & 0x02) == 0 {
		offset = 13
	}
	if len(data) <= offset {
		return nil, false, false, 0, false
	}
	randomAccess = (data[8] & 0x01) == 0
	return data[offset:], randomAccess, false, 0, randomAccess
}

// Decode 解码下一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64
// 页面耗尽时返回io.EOF，后续解码不会修改已返回的图像
// 返回: image.Image 图像, error 错误信息
func (d *Decoder) Decode() (image.Image, error) {
	return d.decodeNext(false)
}

// DecodeNative 解码下一页为原生格式
// 黑白页面直接返回1位打包*Image，彩色页面返回*image.NRGBA64
// 页面耗尽时返回io.EOF，后续解码不会修改已返回的图像
// 返回: image.Image 图像, error 错误信息
func (d *Decoder) DecodeNative() (image.Image, error) {
	return d.decodeNext(true)
}

// DecodePacked 解码下一页并直接返回只读1位打包黑白位图视图
// 黑白页面零拷贝返回1位打包视图（Inverted为true，0为白色、1为黑色），避免展开8位灰度
// 彩色页面返回ErrColorPage，页面耗尽时返回io.EOF，后续解码不会修改已返回的位图
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func (d *Decoder) DecodePacked() (PackedBitmap, error) {
	if d.doc == nil {
		return PackedBitmap{}, errors.New("decoder not initialized")
	}
	bm, err := d.doc.DecodePacked()
	d.pageIndex = d.doc.pageIndex
	return bm, err
}

// DecodeAll 解码所有剩余页面
// 多页且无跨页非全局段依赖时自动启用多核并发解码并严格保持页序
// 正常结束时错误为nil，解码失败时同时返回已完成的页面和错误
// 返回: []image.Image 图像列表, error 错误信息
func (d *Decoder) DecodeAll() ([]image.Image, error) {
	if d.doc != nil && resolveWorkers(d.workers) > 1 && d.doc.canParallelDecodeAll() {
		images, _, ok, err := d.decodeAllParallel(false)
		if ok {
			return images, err
		}
		if err != nil {
			return nil, err
		}
	}
	var images []image.Image
	for {
		if d.doc != nil {
			if err := checkContext(d.doc.ctx); err != nil {
				return images, err
			}
		}
		img, err := d.Decode()
		if err == io.EOF {
			break
		}
		if err != nil {
			return images, err
		}
		if d.doc != nil && d.doc.budget != nil {
			var pageBytes uint64
			switch im := img.(type) {
			case *image.Gray:
				pageBytes = uint64(len(im.Pix))
			case *image.NRGBA64:
				pageBytes = uint64(len(im.Pix))
			}
			if err := d.doc.budget.reserveMemory(pageBytes); err != nil {
				return images, err
			}
		}
		images = append(images, img)
	}
	return images, nil
}

// DecodeAllPacked 将所有剩余黑白页面解码为只读1位打包位图视图列表
// 多页且无跨页非全局段依赖时自动启用多核并发解码并严格保持页序
// 正常结束时错误为nil，遇彩色页面或解码失败时同时返回已完成的页面与错误
// 返回: []PackedBitmap 打包位图列表, error 错误信息
func (d *Decoder) DecodeAllPacked() ([]PackedBitmap, error) {
	if d.doc != nil && resolveWorkers(d.workers) > 1 && d.doc.canParallelDecodeAll() {
		_, bitmaps, ok, err := d.decodeAllParallel(true)
		if ok {
			return bitmaps, err
		}
		if err != nil {
			return nil, err
		}
	}
	var bitmaps []PackedBitmap
	for {
		if d.doc != nil {
			if err := checkContext(d.doc.ctx); err != nil {
				return bitmaps, err
			}
		}
		bm, err := d.DecodePacked()
		if err == io.EOF {
			break
		}
		if err != nil {
			return bitmaps, err
		}
		if d.doc != nil && d.doc.budget != nil {
			if err := d.doc.budget.reserveMemory(uint64(len(bm.Pix))); err != nil {
				return bitmaps, err
			}
		}
		bitmaps = append(bitmaps, bm)
	}
	return bitmaps, nil
}

// GetDocument 获取文档对象
// 返回解码器使用的内部对象而非副本，其状态随解码推进而变化
// 返回: *Document 文档对象
func (d *Decoder) GetDocument() *Document {
	return d.doc
}

// decodeAllParallel 按可配置并发核数多核并行解码全部页面并严格保序提交
// 入参: packed 是否解码为1位打包位图视图
// 返回: []image.Image 标准图像列表, []PackedBitmap 打包位图列表, bool 是否由并行路径接管, error 错误信息
func (d *Decoder) decodeAllParallel(packed bool) ([]image.Image, []PackedBitmap, bool, error) {
	plan, err := d.doc.scanMultiPagePlan(packed)
	if err != nil {
		return nil, nil, false, err
	}
	if plan == nil {
		return nil, nil, false, nil
	}
	sharedGlobals, globalList, globalMem, ok, err := d.doc.predecodePlanGlobals(plan)
	if err != nil {
		return nil, nil, false, err
	}
	if !ok {
		return nil, nil, false, nil
	}
	releasePlanGlobals := func() {
		for _, seg := range globalList {
			if seg.SymbolDict != nil {
				seg.SymbolDict.releaseSlabs()
			}
			releaseSegmentPooledContexts(seg)
		}
	}
	totalWorkers := resolveWorkers(d.workers)
	workers := min(totalWorkers, len(plan.pages))
	var limits Limits
	var baseUsed uint64
	if d.doc.budget != nil {
		limits = d.doc.budget.limits
		baseUsed = d.doc.budget.usedMemory
	} else {
		limits = (Limits{}).normalized()
	}
	if globalMem > limits.MaxMemoryBytes || baseUsed > limits.MaxMemoryBytes-globalMem {
		releasePlanGlobals()
		return nil, nil, false, nil
	}
	avail := limits.MaxMemoryBytes - baseUsed - globalMem
	if plan.pagePeakEst > 0 {
		byMem := avail / plan.pagePeakEst
		if byMem < uint64(workers) {
			workers = int(byMem)
		}
	}
	if workers < 2 {
		releasePlanGlobals()
		return nil, nil, false, nil
	}
	if d.doc.budget != nil && globalMem > 0 {
		if err := d.doc.budget.reserveMemory(globalMem); err != nil {
			releasePlanGlobals()
			return nil, nil, false, nil
		}
	}
	pageRegionWorkers := max(1, totalWorkers/workers)
	perWorkerLimits := limits
	perWorkerLimits.MaxMemoryBytes = max(uint64(1), avail/uint64(workers))
	workCtx, cancel := context.WithCancel(d.doc.ctx)
	jobs := make(chan pageDecodeJob, workers)
	slots := make([]chan pageDecodeResult, workers)
	for i := range slots {
		slots[i] = make(chan pageDecodeResult, 1)
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for job := range jobs {
				job.slot <- d.doc.decodePlanPage(workCtx, sharedGlobals, plan.pages[job.index], packed, newDecodeBudget(perWorkerLimits), pageRegionWorkers)
			}
		}()
	}
	workersStopped := false
	stopWorkers := func() {
		if workersStopped {
			return
		}
		workersStopped = true
		cancel()
		close(jobs)
		wg.Wait()
		for i := range slots {
			select {
			case <-slots[i]:
			default:
			}
		}
	}
	nextSubmit := 0
	for ; nextSubmit < workers; nextSubmit++ {
		jobs <- pageDecodeJob{index: nextSubmit, slot: slots[nextSubmit]}
	}
	var images []image.Image
	var bitmaps []PackedBitmap
	if packed {
		bitmaps = make([]PackedBitmap, 0, len(plan.pages))
	} else {
		images = make([]image.Image, 0, len(plan.pages))
	}
	committedInfos := make([]*PageInfo, 0, len(plan.pages))
	var reservedOut uint64
	var retErr error
	for p := 0; p < len(plan.pages); p++ {
		var res pageDecodeResult
		if !workersStopped {
			slot := slots[p%workers]
			res = <-slot
			if ctxErr := checkContext(d.doc.ctx); ctxErr != nil {
				retErr = ctxErr
				break
			}
			if res.err != nil && errors.Is(res.err, ErrLimitExceeded) && d.doc.budget != nil {
				rem := uint64(0)
				if d.doc.budget.limits.MaxMemoryBytes > d.doc.budget.usedMemory {
					rem = d.doc.budget.limits.MaxMemoryBytes - d.doc.budget.usedMemory
				}
				if rem > perWorkerLimits.MaxMemoryBytes {
					stopWorkers()
					if ctxErr := checkContext(d.doc.ctx); ctxErr != nil {
						retErr = ctxErr
						break
					}
					retryLimits := limits
					retryLimits.MaxMemoryBytes = rem
					res = d.doc.decodePlanPage(d.doc.ctx, sharedGlobals, plan.pages[p], packed, newDecodeBudget(retryLimits), totalWorkers)
				}
			}
		} else {
			if ctxErr := checkContext(d.doc.ctx); ctxErr != nil {
				retErr = ctxErr
				break
			}
			rem := limits.MaxMemoryBytes
			if d.doc.budget != nil {
				if d.doc.budget.limits.MaxMemoryBytes > d.doc.budget.usedMemory {
					rem = d.doc.budget.limits.MaxMemoryBytes - d.doc.budget.usedMemory
				} else {
					rem = 0
				}
			}
			if rem == 0 {
				retErr = &LimitError{Resource: "memory", Limit: limits.MaxMemoryBytes, Required: limits.MaxMemoryBytes + 1}
				break
			}
			retryLimits := limits
			retryLimits.MaxMemoryBytes = rem
			res = d.doc.decodePlanPage(d.doc.ctx, sharedGlobals, plan.pages[p], packed, newDecodeBudget(retryLimits), totalWorkers)
		}
		if ctxErr := checkContext(d.doc.ctx); ctxErr != nil {
			retErr = ctxErr
			break
		}
		if res.err != nil {
			retErr = res.err
			break
		}
		if d.doc.budget != nil {
			if err := d.doc.budget.checkAddMemory(res.peakBytes); err != nil {
				retErr = err
				break
			}
			if err := d.doc.budget.reserveMemory(res.outBytes); err != nil {
				retErr = err
				break
			}
			reservedOut += res.outBytes
		}
		if res.pageInfo != nil {
			committedInfos = append(committedInfos, res.pageInfo)
		}
		if packed {
			bitmaps = append(bitmaps, res.packed)
		} else {
			images = append(images, res.img)
		}
		if !workersStopped && nextSubmit < len(plan.pages) {
			jobs <- pageDecodeJob{index: nextSubmit, slot: slots[p%workers]}
			nextSubmit++
		}
	}
	stopWorkers()
	if retErr == nil {
		d.doc.pageInfoList = append(d.doc.pageInfoList, committedInfos...)
		d.doc.pageIndex += uint32(len(plan.pages))
		d.pageIndex = d.doc.pageIndex
		for _, seg := range globalList {
			d.doc.addSegment(seg)
		}
		if d.doc.Grouped {
			d.doc.groupedParsed = true
			d.doc.groupedIndex = len(d.doc.segmentList)
		}
		d.doc.stream.SetOffset(uint32(len(d.doc.stream.data)))
	} else {
		releasePlanGlobals()
		if d.doc.budget != nil {
			if reservedOut > 0 {
				d.doc.budget.releaseMemory(reservedOut)
			}
			if globalMem > 0 {
				d.doc.budget.releaseMemory(globalMem)
			}
		}
	}
	return images, bitmaps, true, retErr
}

// decodeNext 解码下一页并按需返回标准图像或原生1位打包图像
// 入参: native 是否返回原生图像
// 返回: image.Image 图像, error 错误信息
func (d *Decoder) decodeNext(native bool) (image.Image, error) {
	if d.doc == nil {
		return nil, errors.New("decoder not initialized")
	}
	prevRetain := d.doc.retainPage
	d.doc.retainPage = native
	defer func() { d.doc.retainPage = prevRetain }()
	if err := d.doc.stepToNextPage(); err != nil {
		return nil, err
	}
	defer d.doc.releaseCurrentPage()
	d.doc.pageIndex++
	d.pageIndex = d.doc.pageIndex
	if !native && d.doc.colorPage == nil && d.doc.budget != nil {
		outBytes, err := checkProduct("memory", uint64(d.doc.page.Width()), uint64(d.doc.page.Height()), d.doc.budget.limits.MaxMemoryBytes)
		if err != nil {
			return nil, err
		}
		if err := d.doc.budget.checkAddMemory(outBytes); err != nil {
			return nil, err
		}
	}
	var img image.Image
	if native {
		if d.doc.colorPage == nil {
			d.doc.pagePooled = false
		}
		img = d.doc.pageNativeImage()
	} else {
		img = d.doc.pageImage()
	}
	return img, nil
}

// parseGlobalSegments 解析全局段
// 返回: error 错误信息
func (d *Document) parseGlobalSegments() error {
	if d == nil || d.globalContext == nil {
		return nil
	}
	return d.globalContext.decodeGlobalSegments()
}

// Write 捕获写入切片，单次写入零拷贝保留，多次写入自动合并
// 入参: p 写入切片
// 返回: int 写入字节数, error 错误信息
func (w *bytesSliceCapture) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		w.data = p
	} else {
		if w.calls == 2 {
			copied := make([]byte, len(w.data), len(w.data)+len(p))
			copy(copied, w.data)
			w.data = copied
		}
		w.data = append(w.data, p...)
	}
	return len(p), nil
}
