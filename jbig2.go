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

// Package jbig2 高性能、纯 Go 语言实现的 JBIG2 图像编解码库
package jbig2

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
)

// jbig2Signature JBIG2文件签名
var jbig2Signature = []byte{0x97, 0x4A, 0x42, 0x32, 0x0D, 0x0A, 0x1A, 0x0A}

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

// Decoder JBIG2解码器
type Decoder struct {
	doc       *Document
	pageIndex uint32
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
// 创建时读取r的全部数据，不关闭r，页面在调用Decode或DecodeAll时解码
// 入参: r 读取器
// 返回: *Decoder 解码器, error 错误信息
func NewDecoder(r io.Reader) (*Decoder, error) {
	return newDecoder(r, nil, nil, false, nil)
}

// NewDecoderWithOptions 按指定选项创建解码器
// 创建时在资源限制与上下文约束内读取r的全部数据，不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithOptions(r io.Reader, opts *DecodeOptions) (*Decoder, error) {
	return newDecoder(r, nil, nil, false, opts)
}

// NewDecoderWithGlobals 创建带全局段的解码器
// 创建时读取r的全部数据并解析全局段，不关闭r
// r可提供完整文件或不含文件头的嵌入段数据，不需要全局段时globals可为nil
// 直接引用globals，不复制全局段数据
// 入参: r 读取器, globals 全局段数据
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithGlobals(r io.Reader, globals []byte) (*Decoder, error) {
	return newDecoder(r, globals, nil, true, nil)
}

// NewDecoderWithGlobalsAndOptions 按指定选项创建带全局段的解码器
// 创建时在资源限制与上下文约束内读取r的全部数据并解析全局段，不关闭r
// 直接引用globals，不复制全局段数据
// 入参: r 读取器, globals 全局段数据, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithGlobalsAndOptions(r io.Reader, globals []byte, opts *DecodeOptions) (*Decoder, error) {
	return newDecoder(r, globals, nil, true, opts)
}

// NewDecoderWithParsedGlobals 使用预解析全局段创建解码器
// 创建时读取r的全部数据，不关闭r，多个并发解码器可安全共享同一globals实例
// 入参: r 读取器, globals 预解析全局段集合，可为nil
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithParsedGlobals(r io.Reader, globals *Globals) (*Decoder, error) {
	return newDecoder(r, nil, globals, true, nil)
}

// NewDecoderWithParsedGlobalsAndOptions 按指定选项使用预解析全局段创建解码器
// 创建时在资源限制与上下文约束内读取r的全部数据，不关闭r，多个并发解码器可安全共享同一globals实例
// 入参: r 读取器, globals 预解析全局段集合，可为nil, opts 解码选项，为nil时使用默认配置
// 返回: *Decoder 解码器, error 错误信息
func NewDecoderWithParsedGlobalsAndOptions(r io.Reader, globals *Globals, opts *DecodeOptions) (*Decoder, error) {
	return newDecoder(r, nil, globals, true, opts)
}

// newDecoder 创建解码器并按需识别嵌入数据
// 入参: r 读取器, globals 全局段数据, parsedGlobals 预解析全局段, embedded 是否允许嵌入数据, opts 解码选项
// 返回: *Decoder 解码器, error 错误信息
func newDecoder(r io.Reader, globals []byte, parsedGlobals *Globals, embedded bool, opts *DecodeOptions) (*Decoder, error) {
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
	data, err := readDecoderData(ctx, r, limits)
	if err != nil {
		return nil, err
	}
	hasGlobals := len(globals) > 0 || (parsedGlobals != nil && parsedGlobals.hasData)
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
		doc.ctx = ctx
		doc.budget = budget
		doc.globalContext = parsedGlobals.attachDocument(ctx, budget)
		return &Decoder{doc: doc, pageIndex: 0}, nil
	}
	doc = NewDocument(data, globals, randomAccess, littleEndian)
	doc.OrgMode = orgMode
	doc.Grouped = grouped
	doc.ctx = ctx
	doc.budget = budget
	if doc.globalContext != nil {
		doc.globalContext.ctx = ctx
		doc.globalContext.budget = doc.budget
	}
	if err := doc.parseGlobalSegments(); err != nil {
		return nil, err
	}
	return &Decoder{doc: doc, pageIndex: 0}, nil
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

// parseGlobalSegments 解析全局段
// 返回: error 错误信息
func (d *Document) parseGlobalSegments() error {
	if d == nil || d.globalContext == nil {
		return nil
	}
	return d.globalContext.decodeGlobalSegments()
}

// readDecoderData 读取解码数据
// 入参: ctx 上下文, r 读取器, limits 资源限制
// 返回: []byte 数据, error 错误信息
func readDecoderData(ctx context.Context, r io.Reader, limits Limits) ([]byte, error) {
	data, err := readAllLimited(ctx, r, limits.MaxInputBytes, "input bytes")
	if err != nil {
		return nil, err
	}
	return normalizeDecoderData(ctx, data, limits)
}

// normalizeDecoderData 解压CWS封装并定位其中的JBIG2数据，其他输入保持不变
// 入参: ctx 上下文, data 数据, limits 资源限制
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

// decodeNext 解码下一页并按需返回标准图像或原生1位打包图像
// 入参: native 是否返回原生图像
// 返回: image.Image 图像, error 错误信息
func (d *Decoder) decodeNext(native bool) (image.Image, error) {
	if d.doc == nil {
		return nil, errors.New("decoder not initialized")
	}
	for {
		if err := checkContext(d.doc.ctx); err != nil {
			return nil, err
		}
		res := d.doc.DecodeSequential()
		switch res {
		case ResultEndReached:
			if !d.doc.inPage || d.doc.page == nil {
				return nil, io.EOF
			}
			d.doc.inPage = false
		case ResultPageCompleted:
			if d.doc.page == nil {
				return nil, errors.New("page completed but no image found")
			}
		case ResultFailure:
			if d.doc.err != nil {
				return nil, d.doc.err
			}
			return nil, errors.New("decoding failed")
		default:
			continue
		}
		d.pageIndex++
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
			img = d.doc.pageNativeImage()
		} else {
			img = d.doc.pageImage()
		}
		pageAssoc := d.doc.currentPageAssoc
		if pageAssoc == 0 {
			pageAssoc = d.pageIndex
		}
		d.doc.ReleasePageSegments(pageAssoc)
		d.doc.page = nil
		d.doc.colorPage = nil
		_ = d.doc.setPageMemory(0)
		return img, nil
	}
}

// DecodeAll 解码所有剩余页面
// 正常结束时错误为nil，解码失败时同时返回已完成的页面和错误
// 返回: []image.Image 图像列表, error 错误信息
func (d *Decoder) DecodeAll() ([]image.Image, error) {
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

// GetDocument 获取文档对象
// 返回解码器使用的内部对象而非副本，其状态随解码推进而变化
// 返回: *Document 文档对象
func (d *Decoder) GetDocument() *Document {
	return d.doc
}

// Decode 解码JBIG2数据包含的第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 读取r的全部数据，不关闭r
// 入参: r 读取器
// 返回: image.Image 图像, error 错误信息
func Decode(r io.Reader) (image.Image, error) {
	return DecodeWithOptions(r, nil)
}

// DecodeWithOptions 按指定选项解码JBIG2数据包含的第一页
// 黑白页面返回*image.Gray，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 在资源限制与上下文约束内读取r的全部数据，不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: image.Image 图像, error 错误信息
func DecodeWithOptions(r io.Reader, opts *DecodeOptions) (image.Image, error) {
	dec, err := NewDecoderWithOptions(r, opts)
	if err != nil {
		return nil, err
	}
	return dec.Decode()
}

// DecodeNative 解码JBIG2数据包含的第一页为原生格式
// 黑白页面直接返回1位打包*Image，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 读取r的全部数据，不关闭r
// 入参: r 读取器
// 返回: image.Image 图像, error 错误信息
func DecodeNative(r io.Reader) (image.Image, error) {
	return DecodeNativeWithOptions(r, nil)
}

// DecodeNativeWithOptions 按指定选项解码JBIG2数据包含的第一页为原生格式
// 黑白页面直接返回1位打包*Image，彩色页面返回*image.NRGBA64，无页面时返回io.EOF
// 在资源限制与Context约束内读取r的全部数据，不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: image.Image 图像, error 错误信息
func DecodeNativeWithOptions(r io.Reader, opts *DecodeOptions) (image.Image, error) {
	dec, err := NewDecoderWithOptions(r, opts)
	if err != nil {
		return nil, err
	}
	return dec.DecodeNative()
}

// DecodeConfig 获取JBIG2首页配置
// 黑白页面使用color.GrayModel，彩色页面使用color.NRGBA64Model
// 页面头未指定高度时使用已解析的页面高度，读取r的全部数据且不关闭r
// 入参: r 读取器
// 返回: image.Config 图像配置, error 错误信息
func DecodeConfig(r io.Reader) (image.Config, error) {
	return DecodeConfigWithOptions(r, nil)
}

// DecodeConfigWithOptions 按指定选项获取JBIG2首页配置
// 黑白页面使用color.GrayModel，彩色页面使用color.NRGBA64Model
// 页面头未指定高度时使用已解析的页面高度，在资源限制与Context约束内读取r且不关闭r
// 入参: r 读取器, opts 解码选项，为nil时使用默认配置
// 返回: image.Config 图像配置, error 错误信息
func DecodeConfigWithOptions(r io.Reader, opts *DecodeOptions) (image.Config, error) {
	dec, err := NewDecoderWithOptions(r, opts)
	if err != nil {
		return image.Config{}, err
	}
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

// init 向image包注册JBIG2解码器
func init() {
	image.RegisterFormat("jbig2", "\x97\x4A\x42\x32\x0D\x0A\x1A\x0A", Decode, DecodeConfig)
}

// ToGoImage 转换为Go标准库灰度图像
// 返回独立的*image.Gray，位值0转换为白色，位值1转换为黑色，接收者为nil时返回nil
// 返回: image.Image 图像
func (i *Image) ToGoImage() image.Image {
	if i == nil {
		return nil
	}
	rect := image.Rect(0, 0, int(i.width), int(i.height))
	img := image.NewGray(rect)
	w, h := int(i.width), int(i.height)
	fullBytes := w >> 3
	for y := 0; y < h; y++ {
		src := i.data[int32(y)*i.stride:]
		dst := img.Pix[y*img.Stride:]
		byteIndex := 0
		for ; byteIndex+4 <= fullBytes; byteIndex += 4 {
			srcBlock := src[byteIndex : byteIndex+4]
			dstBlock := dst[byteIndex<<3 : (byteIndex+4)<<3]
			binary.BigEndian.PutUint64(dstBlock, expandGrayByte(srcBlock[0]))
			binary.BigEndian.PutUint64(dstBlock[8:], expandGrayByte(srcBlock[1]))
			binary.BigEndian.PutUint64(dstBlock[16:], expandGrayByte(srcBlock[2]))
			binary.BigEndian.PutUint64(dstBlock[24:], expandGrayByte(srcBlock[3]))
		}
		for ; byteIndex < fullBytes; byteIndex++ {
			x := byteIndex << 3
			binary.BigEndian.PutUint64(dst[x:], expandGrayByte(src[byteIndex]))
		}
		for x := fullBytes << 3; x < w; x++ {
			dst[x] = ((src[x>>3] >> uint(7-(x&7))) & 1) - 1
		}
	}
	return img
}

// expandGrayByte 将一个打包字节展开为8个灰度像素
// 入参: value 打包像素
// 返回: uint64 灰度像素
func expandGrayByte(value byte) uint64 {
	return grayByteTable[value]
}
