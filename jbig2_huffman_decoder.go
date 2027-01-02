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
	"errors"
	"math"
	"sync"
)

// 霍夫曼解码常量
const (
	maxHuffmanCodeLength = 32
	huffmanLUTBits       = 9
	huffmanLUTSize       = 1 << huffmanLUTBits
)

// kHuffmanTables 标准霍夫曼表集
var kHuffmanTables = []standardTableDef{
	{false, nil},
	{false, []TableLine{{1, 4, 0}, {2, 8, 16}, {3, 16, 272}, {3, 32, 65808}}},
	{true, []TableLine{{1, 0, 0}, {2, 0, 1}, {3, 0, 2}, {4, 3, 3}, {5, 6, 11}, {6, 32, 75}, {6, -1, 0}}},
	{true, []TableLine{{8, 8, -256}, {1, 0, 0}, {2, 0, 1}, {3, 0, 2}, {4, 3, 3}, {5, 6, 11}, {8, 32, -257}, {7, 32, 75}, {6, -1, 0}}},
	{false, []TableLine{{1, 0, 1}, {2, 0, 2}, {3, 0, 3}, {4, 3, 4}, {5, 6, 12}, {5, 32, 76}}},
	{false, []TableLine{{7, 8, -255}, {1, 0, 1}, {2, 0, 2}, {3, 0, 3}, {4, 3, 4}, {5, 6, 12}, {7, 32, -256}, {6, 32, 76}}},
	{false, []TableLine{{5, 10, -2048}, {4, 9, -1024}, {4, 8, -512}, {4, 7, -256}, {5, 6, -128}, {5, 5, -64}, {4, 5, -32}, {2, 7, 0}, {3, 7, 128}, {3, 8, 256}, {4, 9, 512}, {4, 10, 1024}, {6, 32, -2049}, {6, 32, 2048}}},
	{false, []TableLine{{4, 9, -1024}, {3, 8, -512}, {4, 7, -256}, {5, 6, -128}, {5, 5, -64}, {4, 5, -32}, {4, 5, 0}, {5, 5, 32}, {5, 6, 64}, {4, 7, 128}, {3, 8, 256}, {3, 9, 512}, {3, 10, 1024}, {5, 32, -1025}, {5, 32, 2048}}},
	{true, []TableLine{{8, 3, -15}, {9, 1, -7}, {8, 1, -5}, {9, 0, -3}, {7, 0, -2}, {4, 0, -1}, {2, 1, 0}, {5, 0, 2}, {6, 0, 3}, {3, 4, 4}, {6, 1, 20}, {4, 4, 22}, {4, 5, 38}, {5, 6, 70}, {5, 7, 134}, {6, 7, 262}, {7, 8, 390}, {6, 10, 646}, {9, 32, -16}, {9, 32, 1670}, {2, -1, 0}}},
	{true, []TableLine{{8, 4, -31}, {9, 2, -15}, {8, 2, -11}, {9, 1, -7}, {7, 1, -5}, {4, 1, -3}, {3, 1, -1}, {3, 1, 1}, {5, 1, 3}, {6, 1, 5}, {3, 5, 7}, {6, 2, 39}, {4, 5, 43}, {4, 6, 75}, {5, 7, 139}, {5, 8, 267}, {6, 8, 523}, {7, 9, 779}, {6, 11, 1291}, {9, 32, -32}, {9, 32, 3339}, {2, -1, 0}}},
	{true, []TableLine{{7, 4, -21}, {8, 0, -5}, {7, 0, -4}, {5, 0, -3}, {2, 2, -2}, {5, 0, 2}, {6, 0, 3}, {7, 0, 4}, {8, 0, 5}, {2, 6, 6}, {5, 5, 70}, {6, 5, 102}, {6, 6, 134}, {6, 7, 198}, {6, 8, 326}, {6, 9, 582}, {6, 10, 1094}, {7, 11, 2118}, {8, 32, -22}, {8, 32, 4166}, {2, -1, 0}}},
	{false, []TableLine{{1, 0, 1}, {2, 1, 2}, {4, 0, 4}, {4, 1, 5}, {5, 1, 7}, {5, 2, 9}, {6, 2, 13}, {7, 2, 17}, {7, 3, 21}, {7, 4, 29}, {7, 5, 45}, {7, 6, 77}, {7, 32, 141}}},
	{false, []TableLine{{1, 0, 1}, {2, 0, 2}, {3, 1, 3}, {5, 0, 5}, {5, 1, 6}, {6, 1, 8}, {7, 0, 10}, {7, 1, 11}, {7, 2, 13}, {7, 3, 17}, {7, 4, 25}, {8, 5, 41}, {8, 32, 73}}},
	{false, []TableLine{{1, 0, 1}, {3, 0, 2}, {4, 0, 3}, {5, 0, 4}, {4, 1, 5}, {3, 3, 7}, {6, 1, 15}, {6, 2, 17}, {6, 3, 21}, {6, 4, 29}, {6, 5, 45}, {7, 6, 77}, {7, 32, 141}}},
	{false, []TableLine{{3, 0, -2}, {3, 0, -1}, {1, 0, 0}, {3, 0, 1}, {3, 0, 2}}},
	{false, []TableLine{{7, 4, -24}, {6, 2, -8}, {5, 1, -4}, {4, 0, -2}, {3, 0, -1}, {1, 0, 0}, {3, 0, 1}, {4, 0, 2}, {5, 1, 3}, {6, 2, 5}, {7, 4, 9}, {7, 32, -25}, {7, 32, 25}}},
}

// standardHuffmanOnce与standardHuffmanTables缓存只读标准霍夫曼表单例及错误哨兵
var (
	standardHuffmanOnce   sync.Once
	standardHuffmanTables [16]*HuffmanTable
	errHuffmanOOB         = errors.New("out of bounds")
	errHuffmanInvalid     = errors.New("invalid huffman code")
)

// TableLine 霍夫曼表条目的前缀长度、范围位数及基值
type TableLine struct {
	PrefLen  int32
	RangeLen int32
	RangeLow int32
}

// HuffmanTable 霍夫曼表
// IsOK方法返回表是否构建成功，修改字段不会同步更新已生成的解码索引
type HuffmanTable struct {
	HTOOB    bool
	NTEMP    uint32
	CODES    []HuffmanCode
	RANGELEN []int32
	RANGELOW []int32
	Ok       bool
	decoder  *huffmanCodeIndex
}

// huffmanCodeIndex 规范霍夫曼解码索引
type huffmanCodeIndex struct {
	maxCodeLen   uint32
	lutBits      uint32
	lut          [huffmanLUTSize]uint32
	firstCodes   [maxHuffmanCodeLength + 1]uint32
	codeCounts   [maxHuffmanCodeLength + 1]uint32
	firstIndexes [maxHuffmanCodeLength + 1]int
	indexes      []int
}

// HuffmanDecoder 霍夫曼解码器
type HuffmanDecoder struct {
	stream *BitStream
}

// huffBitReader 面向霍夫曼热循环的64位寄存器顺向位缓存
type huffBitReader struct {
	data    []byte
	bytePos uint32
	bitBuf  uint64
	bitCnt  uint32
}

// standardTableDef 标准表定义
type standardTableDef struct {
	HTOOB bool
	Lines []TableLine
}

// NewStandardTable 获取预构建的标准霍夫曼表独立副本，共享只读解码索引
// 索引无效时返回无效表，表的IsOK方法返回false
// 入参: idx 表索引，范围为1至15
// 返回: *HuffmanTable 霍夫曼表
func NewStandardTable(idx int) *HuffmanTable {
	base := standardTable(idx)
	if !base.Ok {
		return &HuffmanTable{}
	}
	copied := *base
	copied.CODES = append([]HuffmanCode(nil), base.CODES...)
	copied.RANGELEN = append([]int32(nil), base.RANGELEN...)
	copied.RANGELOW = append([]int32(nil), base.RANGELOW...)
	return &copied
}

// NewTableFromStream 从流创建霍夫曼表
// 推进位流位置；解析失败时，表的IsOK方法返回false
// 入参: stream 位流
// 返回: *HuffmanTable 霍夫曼表
func NewTableFromStream(stream *BitStream) *HuffmanTable {
	ht := &HuffmanTable{}
	ht.parseFromCodedBuffer(stream)
	return ht
}

// newTableFromStreamContext 在上下文约束内从流创建自定义霍夫曼表
// 入参: ctx 上下文, stream 位流
// 返回: *HuffmanTable 霍夫曼表, error 取消错误
func newTableFromStreamContext(ctx context.Context, stream *BitStream) (*HuffmanTable, error) {
	ht := &HuffmanTable{}
	_, err := ht.parseFromCodedBufferContext(ctx, stream)
	return ht, err
}

// NewHuffmanDecoder 创建霍夫曼解码器
// 入参: stream 位流
// 返回: *HuffmanDecoder 解码器
func NewHuffmanDecoder(stream *BitStream) *HuffmanDecoder {
	return &HuffmanDecoder{stream: stream}
}

// HuffmanAssignCode 为霍夫曼表分配编码
// 根据Codelen生成规范编码并写入原切片的Code字段，不改变条目顺序
// 入参: symcodes 霍夫曼编码列表
// 返回: error 错误信息
func HuffmanAssignCode(symcodes []HuffmanCode) error {
	_, _, firstCodes, err := huffmanCodeLayout(symcodes)
	if err != nil {
		return err
	}
	assignHuffmanCodes(symcodes, firstCodes)
	return nil
}

// initStandardHuffmanTables 预构建ITU-T T.88标准霍夫曼表1至15
func initStandardHuffmanTables() {
	for idx := 1; idx < len(kHuffmanTables); idx++ {
		ht := &HuffmanTable{}
		ht.parseFromStandardTable(idx)
		standardHuffmanTables[idx] = ht
	}
}

// standardTable 返回内部共享只读标准霍夫曼表单例，调用方不得修改
// 入参: idx 表索引，范围为1至15
// 返回: *HuffmanTable 霍夫曼表
func standardTable(idx int) *HuffmanTable {
	if idx < 1 || idx >= len(kHuffmanTables) {
		return &HuffmanTable{}
	}
	standardHuffmanOnce.Do(initStandardHuffmanTables)
	return standardHuffmanTables[idx]
}

// assignHuffmanCodes 分配规范霍夫曼编码
// 入参: symcodes 霍夫曼编码列表, firstCodes 各码长首码
func assignHuffmanCodes(symcodes []HuffmanCode, firstCodes [maxHuffmanCodeLength + 1]uint32) {
	nextCodes := firstCodes
	for i := range symcodes {
		length := symcodes[i].Codelen
		if length <= 0 {
			continue
		}
		symcodes[i].Code = int32(nextCodes[length])
		nextCodes[length]++
	}
}

// newHuffmanCodeIndex 创建规范霍夫曼解码索引
// 入参: codes 霍夫曼编码
// 返回: *huffmanCodeIndex 解码索引, error 错误信息
func newHuffmanCodeIndex(codes []HuffmanCode) (*huffmanCodeIndex, error) {
	maxCodeLen, codeCounts, firstCodes, err := huffmanCodeLayout(codes)
	if err != nil {
		return nil, err
	}
	return buildHuffmanCodeIndex(codes, maxCodeLen, codeCounts, firstCodes), nil
}

// buildHuffmanCodeIndex 构建规范霍夫曼解码索引
// 入参: codes 霍夫曼码字, maxCodeLen 最大码长, codeCounts 各码长的码字数量, firstCodes 各码长的首个码字
// 返回: *huffmanCodeIndex 解码索引
func buildHuffmanCodeIndex(
	codes []HuffmanCode,
	maxCodeLen uint32,
	codeCounts [maxHuffmanCodeLength + 1]uint32,
	firstCodes [maxHuffmanCodeLength + 1]uint32,
) *huffmanCodeIndex {
	var firstIndexes [maxHuffmanCodeLength + 1]int
	total := 0
	for length := uint32(1); length <= maxCodeLen; length++ {
		firstIndexes[length] = total
		total += int(codeCounts[length])
	}
	indexes := make([]int, total)
	nextIndexes := firstIndexes
	for index, code := range codes {
		if code.Codelen <= 0 {
			continue
		}
		length := uint32(code.Codelen)
		indexes[nextIndexes[length]] = index
		nextIndexes[length]++
	}
	idx := &huffmanCodeIndex{
		maxCodeLen:   maxCodeLen,
		firstCodes:   firstCodes,
		codeCounts:   codeCounts,
		firstIndexes: firstIndexes,
		indexes:      indexes,
	}
	if maxCodeLen > 0 && len(codes) < 1<<28 {
		lutBits := min(maxCodeLen, huffmanLUTBits)
		idx.lutBits = lutBits
		for length := uint32(1); length <= lutBits; length++ {
			count := codeCounts[length]
			if count == 0 {
				continue
			}
			firstCode := firstCodes[length]
			firstIndex := firstIndexes[length]
			shift := lutBits - length
			span := uint32(1) << shift
			for k := uint32(0); k < count; k++ {
				entry := (uint32(indexes[firstIndex+int(k)]) << 4) | length
				base := (firstCode + k) << shift
				for j := uint32(0); j < span; j++ {
					idx.lut[base+j] = entry
				}
			}
		}
	}
	return idx
}

// huffmanCodeLayout 计算规范霍夫曼编码布局
// 入参: codes 霍夫曼编码
// 返回: uint32 最大码长, [33]uint32 各码长的码字数量, [33]uint32 各码长的首个码字, error 错误信息
func huffmanCodeLayout(codes []HuffmanCode) (
	uint32,
	[maxHuffmanCodeLength + 1]uint32,
	[maxHuffmanCodeLength + 1]uint32,
	error,
) {
	var codeCounts [maxHuffmanCodeLength + 1]uint32
	var firstCodes [maxHuffmanCodeLength + 1]uint32
	var maxCodeLen uint32
	for _, code := range codes {
		if code.Codelen < 0 || code.Codelen > maxHuffmanCodeLength {
			return 0, codeCounts, firstCodes, errors.New("invalid huffman code length")
		}
		if uint32(code.Codelen) > maxCodeLen {
			maxCodeLen = uint32(code.Codelen)
		}
	}
	for _, code := range codes {
		if code.Codelen > 0 {
			codeCounts[code.Codelen]++
		}
	}
	var firstCode uint64
	for length := uint32(1); length <= maxCodeLen; length++ {
		firstCode = (firstCode + uint64(codeCounts[length-1])) << 1
		if firstCode+uint64(codeCounts[length]) > uint64(1)<<length {
			return 0, codeCounts, firstCodes, errors.New("invalid huffman code lengths")
		}
		firstCodes[length] = uint32(firstCode)
	}
	return maxCodeLen, codeCounts, firstCodes, nil
}

// Size 获取霍夫曼表的条目数
// 返回: uint32 条目数
func (h *HuffmanTable) Size() uint32 {
	return uint32(len(h.CODES))
}

// IsHTOOB 检查霍夫曼表是否包含OOB标志
// 返回: bool 是否包含OOB标志
func (h *HuffmanTable) IsHTOOB() bool {
	return h.HTOOB
}

// IsOK 霍夫曼表是否有效
// 返回: bool 是否有效
func (h *HuffmanTable) IsOK() bool {
	return h.Ok
}

// parseFromStandardTable 根据标准表定义构建解码表
// 入参: idx 表索引
// 返回: bool 是否成功
func (h *HuffmanTable) parseFromStandardTable(idx int) bool {
	if idx < 1 || idx >= len(kHuffmanTables) {
		return false
	}
	def := kHuffmanTables[idx]
	h.HTOOB = def.HTOOB
	h.NTEMP = uint32(len(def.Lines))
	h.CODES = make([]HuffmanCode, h.NTEMP)
	for i := 0; i < int(h.NTEMP); i++ {
		h.CODES[i].Codelen = def.Lines[i].PrefLen
		h.CODES[i].Val1 = def.Lines[i].RangeLen
		h.CODES[i].Val2 = def.Lines[i].RangeLow
		h.CODES[i].LowerRange = def.Lines[i].RangeLen == 32 && def.Lines[i].RangeLow < 0
	}
	return h.finalize()
}

// parseFromCodedBuffer 从位流读取自定义表参数并构建解码表
// 入参: stream 位流
// 返回: bool 是否成功
func (h *HuffmanTable) parseFromCodedBuffer(stream *BitStream) bool {
	ok, _ := h.parseFromCodedBufferContext(nil, stream)
	return ok
}

// parseFromCodedBufferContext 在上下文约束内从位流读取自定义表参数并构建解码表
// 入参: ctx 上下文, stream 位流
// 返回: bool 是否构建成功, error 取消错误
func (h *HuffmanTable) parseFromCodedBufferContext(ctx context.Context, stream *BitStream) (bool, error) {
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	flags, err := stream.Read1Byte()
	if err != nil {
		return false, nil
	}
	h.HTOOB = (flags & 0x01) != 0
	prefixSizeBits := uint32((flags>>1)&0x07) + 1
	rangeSizeBits := uint32((flags>>4)&0x07) + 1
	val, err := stream.ReadInteger()
	if err != nil {
		return false, nil
	}
	lowestValue := int32(val)
	val, err = stream.ReadInteger()
	if err != nil {
		return false, nil
	}
	highestValue := int32(val)
	if lowestValue > highestValue {
		return false, nil
	}
	currentRangeLow := int64(lowestValue)
	for currentRangeLow < int64(highestValue) {
		if len(h.CODES)&63 == 0 {
			if err := checkContext(ctx); err != nil {
				return false, err
			}
		}
		prefixLength, err := stream.ReadNBits(prefixSizeBits)
		if err != nil {
			return false, nil
		}
		rangeLength, err := stream.ReadNBits(rangeSizeBits)
		if err != nil {
			return false, nil
		}
		if prefixLength > maxHuffmanCodeLength || rangeLength > maxHuffmanCodeLength {
			return false, nil
		}
		h.CODES = append(h.CODES, HuffmanCode{
			Codelen: int32(prefixLength),
			Val1:    int32(rangeLength),
			Val2:    int32(currentRangeLow),
		})
		currentRangeLow += int64(1) << rangeLength
	}
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	if lowestValue == math.MinInt32 || currentRangeLow > math.MaxInt32 {
		return false, nil
	}
	prefixLength, err := stream.ReadNBits(prefixSizeBits)
	if err != nil || prefixLength > maxHuffmanCodeLength {
		return false, nil
	}
	h.CODES = append(h.CODES, HuffmanCode{
		Codelen:    int32(prefixLength),
		Val1:       32,
		Val2:       lowestValue - 1,
		LowerRange: true,
	})
	prefixLength, err = stream.ReadNBits(prefixSizeBits)
	if err != nil || prefixLength > maxHuffmanCodeLength {
		return false, nil
	}
	h.CODES = append(h.CODES, HuffmanCode{
		Codelen: int32(prefixLength),
		Val1:    32,
		Val2:    int32(currentRangeLow),
	})
	if h.HTOOB {
		prefixLength, err = stream.ReadNBits(prefixSizeBits)
		if err != nil || prefixLength > maxHuffmanCodeLength {
			return false, nil
		}
		h.CODES = append(h.CODES, HuffmanCode{
			Codelen: int32(prefixLength),
		})
	}
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	h.NTEMP = uint32(len(h.CODES))
	return h.finalize(), nil
}

// extendBuffers 扩展内部缓冲区
func (h *HuffmanTable) extendBuffers() {
	h.RANGELEN = make([]int32, len(h.CODES))
	h.RANGELOW = make([]int32, len(h.CODES))
	for i := range h.CODES {
		h.RANGELEN[i] = h.CODES[i].Val1
		h.RANGELOW[i] = h.CODES[i].Val2
	}
}

// finalize 完成霍夫曼表构建
// 返回: bool 是否成功
func (h *HuffmanTable) finalize() bool {
	h.extendBuffers()
	maxCodeLen, codeCounts, firstCodes, err := huffmanCodeLayout(h.CODES)
	if err != nil {
		h.Ok = false
		return false
	}
	assignHuffmanCodes(h.CODES, firstCodes)
	h.decoder = buildHuffmanCodeIndex(h.CODES, maxCodeLen, codeCounts, firstCodes)
	h.Ok = true
	return true
}

// DecodeAValue 解码一个数值
// 成功时写入result，遇到OOB或解码失败时不修改result
// 入参: table 霍夫曼表, result 解码数值的接收地址
// 返回: int 状态码，0表示成功，JBig2OOB表示越界符，-1表示解码失败
func (h *HuffmanDecoder) DecodeAValue(table *HuffmanTable, result *int32) int {
	dec := table.decoder
	if dec == nil {
		var err error
		dec, err = newHuffmanCodeIndex(table.CODES)
		if err != nil {
			return -1
		}
		table.decoder = dec
	}
	buf, avail := h.stream.peekBits64()
	i, bitLen, err := dec.decodeFromBits(buf, avail)
	if err != nil {
		return -1
	}
	if table.HTOOB && i == len(table.CODES)-1 {
		h.stream.skipBits(bitLen)
		return JBig2OOB
	}
	code := table.CODES[i]
	rlen := code.Val1
	rlow := code.Val2
	if rlen < 0 {
		h.stream.skipBits(bitLen)
		return JBig2OOB
	}
	if rlen > 0 {
		need := uint32(rlen)
		if need > maxHuffmanCodeLength {
			return -1
		}
		var offset uint32
		if bitLen+need <= avail {
			offset = uint32((buf << bitLen) >> (64 - need))
			h.stream.skipBits(bitLen + need)
		} else {
			h.stream.skipBits(bitLen)
			offset, err = h.stream.ReadNBits(need)
			if err != nil {
				return -1
			}
		}
		if code.LowerRange {
			*result = rlow - int32(offset)
		} else {
			*result = rlow + int32(offset)
		}
	} else {
		h.stream.skipBits(bitLen)
		*result = rlow
	}
	return 0
}

// init 从底层位流初始化64位顺向位缓存
// 入参: stream 位流
func (r *huffBitReader) init(stream *BitStream) {
	r.bitBuf = 0
	r.bitCnt = 0
	if stream == nil {
		r.data = nil
		r.bytePos = 0
		return
	}
	r.data = stream.data
	r.bytePos = stream.byteIdx
	if r.bytePos < uint32(len(r.data)) && stream.bitIdx != 0 {
		r.bitBuf = uint64(r.data[r.bytePos]) << (56 + stream.bitIdx)
		r.bitCnt = 8 - stream.bitIdx
		r.bytePos++
	}
	r.refill()
}

// refill 按4字节顺向增量补充64位位缓存，尾部不足4字节时按字节补齐
func (r *huffBitReader) refill() {
	dataLen := uint64(len(r.data))
	for r.bitCnt <= 32 && uint64(r.bytePos)+4 <= dataLen {
		r.bitBuf |= uint64(binary.BigEndian.Uint32(r.data[r.bytePos:])) << (32 - r.bitCnt)
		r.bytePos += 4
		r.bitCnt += 32
	}
	if r.bitCnt <= 56 && uint64(r.bytePos)+4 > dataLen {
		for r.bitCnt <= 56 && uint64(r.bytePos) < dataLen {
			r.bitBuf |= uint64(r.data[r.bytePos]) << (56 - r.bitCnt)
			r.bytePos++
			r.bitCnt += 8
		}
	}
}

// sync 将64位位缓存的已消费位位置写回底层位流
// 入参: stream 位流
func (r *huffBitReader) sync(stream *BitStream) {
	if stream == nil {
		return
	}
	bitPos := uint64(r.bytePos)*8 - uint64(r.bitCnt)
	stream.byteIdx = uint32(bitPos >> 3)
	stream.bitIdx = uint32(bitPos & 7)
}

// read1Bit 从位缓存读取1位
// 返回: uint32 位值, bool 是否读取成功
func (r *huffBitReader) read1Bit() (uint32, bool) {
	if r.bitCnt == 0 {
		r.refill()
		if r.bitCnt == 0 {
			return 0, false
		}
	}
	val := uint32(r.bitBuf >> 63)
	r.bitBuf <<= 1
	r.bitCnt--
	return val, true
}

// readBits 从位缓存读取n位（n<=32）
// 入参: n 位数
// 返回: uint32 位值, bool 是否读取成功
func (r *huffBitReader) readBits(n uint32) (uint32, bool) {
	if n == 0 {
		return 0, true
	}
	if r.bitCnt < n {
		r.refill()
		if r.bitCnt < n {
			return 0, false
		}
	}
	val := uint32(r.bitBuf >> (64 - n))
	r.bitBuf <<= n
	r.bitCnt -= n
	return val, true
}

// decodeIndex 使用64位位缓存解码规范霍夫曼条目索引
// 入参: dec 规范霍夫曼解码索引
// 返回: int 条目索引, error 错误信息
func (r *huffBitReader) decodeIndex(dec *huffmanCodeIndex) (int, error) {
	if r.bitCnt <= 32 {
		r.refill()
	}
	if dec.lutBits > 0 {
		entry := dec.lut[r.bitBuf>>(64-dec.lutBits)]
		if bitLen := entry & 0x0f; bitLen != 0 && bitLen <= r.bitCnt {
			r.bitBuf <<= bitLen
			r.bitCnt -= bitLen
			return int(entry >> 4), nil
		}
	}
	i, bitLen, err := dec.decodeSlow(r.bitBuf, r.bitCnt)
	if err != nil {
		return 0, err
	}
	r.bitBuf <<= bitLen
	r.bitCnt -= bitLen
	return i, nil
}

// decodeValue 使用64位位缓存解码一个霍夫曼数值
// 入参: table 霍夫曼表, result 解码数值接收地址
// 返回: int 状态码，0表示成功，JBig2OOB表示越界符，-1表示解码失败
func (r *huffBitReader) decodeValue(table *HuffmanTable, result *int32) int {
	dec := table.decoder
	if dec == nil {
		var err error
		dec, err = newHuffmanCodeIndex(table.CODES)
		if err != nil {
			return -1
		}
		table.decoder = dec
	}
	if r.bitCnt <= 32 {
		r.refill()
	}
	var i int
	var bitLen uint32
	if dec.lutBits > 0 {
		entry := dec.lut[r.bitBuf>>(64-dec.lutBits)]
		if bl := entry & 0x0f; bl != 0 && bl <= r.bitCnt {
			i = int(entry >> 4)
			bitLen = bl
		}
	}
	if bitLen == 0 {
		var err error
		i, bitLen, err = dec.decodeSlow(r.bitBuf, r.bitCnt)
		if err != nil {
			return -1
		}
	}
	if table.HTOOB && i == len(table.CODES)-1 {
		r.bitBuf <<= bitLen
		r.bitCnt -= bitLen
		return JBig2OOB
	}
	code := table.CODES[i]
	rlen := code.Val1
	rlow := code.Val2
	if rlen < 0 {
		r.bitBuf <<= bitLen
		r.bitCnt -= bitLen
		return JBig2OOB
	}
	if rlen > 0 {
		need := uint32(rlen)
		if need > maxHuffmanCodeLength {
			return -1
		}
		r.bitBuf <<= bitLen
		r.bitCnt -= bitLen
		if r.bitCnt < need {
			r.refill()
			if r.bitCnt < need {
				return -1
			}
		}
		offset := uint32(r.bitBuf >> (64 - need))
		r.bitBuf <<= need
		r.bitCnt -= need
		if code.LowerRange {
			*result = rlow - int32(offset)
		} else {
			*result = rlow + int32(offset)
		}
	} else {
		r.bitBuf <<= bitLen
		r.bitCnt -= bitLen
		*result = rlow
	}
	return 0
}

// Decode 读取一个霍夫曼码字并返回对应条目索引
// 入参: stream 位流
// 返回: int 编码索引, error 错误信息
func (h *huffmanCodeIndex) Decode(stream *BitStream) (int, error) {
	buf, avail := stream.peekBits64()
	i, bitLen, err := h.decodeFromBits(buf, avail)
	if err != nil {
		return 0, err
	}
	stream.skipBits(bitLen)
	return i, nil
}

// decodeFromBits 使用首级直查表快速解码规范霍夫曼码字，长码回退到慢路径
// 入参: buf 高位对齐的位窗口, avail 有效位数
// 返回: int 条目索引, uint32 消耗位数, error 错误信息
func (h *huffmanCodeIndex) decodeFromBits(buf uint64, avail uint32) (int, uint32, error) {
	if h.lutBits > 0 {
		entry := h.lut[buf>>(64-h.lutBits)]
		if bitLen := entry & 0x0f; bitLen != 0 && bitLen <= avail {
			return int(entry >> 4), bitLen, nil
		}
	}
	return h.decodeSlow(buf, avail)
}

// decodeSlow 按规范霍夫曼码长逐位查找超长码字
// 入参: buf 高位对齐的位窗口, avail 有效位数
// 返回: int 条目索引, uint32 消耗位数, error 错误信息
func (h *huffmanCodeIndex) decodeSlow(buf uint64, avail uint32) (int, uint32, error) {
	if h.maxCodeLen == 0 {
		return 0, 0, errHuffmanInvalid
	}
	if avail == 0 {
		return 0, 0, errHuffmanOOB
	}
	if h.lutBits > 0 {
		if entry := h.lut[buf>>(64-h.lutBits)]; entry&0x0f != 0 {
			return 0, 0, errHuffmanOOB
		}
		if h.maxCodeLen <= h.lutBits {
			if avail < h.maxCodeLen {
				return 0, 0, errHuffmanOOB
			}
			return 0, 0, errHuffmanInvalid
		}
		if avail <= h.lutBits {
			return 0, 0, errHuffmanOOB
		}
		code := uint32(buf >> (64 - h.lutBits))
		limit := min(h.maxCodeLen, avail)
		for length := h.lutBits + 1; length <= limit; length++ {
			code = (code << 1) | uint32((buf>>(64-length))&1)
			count := h.codeCounts[length]
			firstCode := h.firstCodes[length]
			if code >= firstCode && code-firstCode < count {
				return h.indexes[h.firstIndexes[length]+int(code-firstCode)], length, nil
			}
		}
		if limit < h.maxCodeLen {
			return 0, 0, errHuffmanOOB
		}
		return 0, 0, errHuffmanInvalid
	}
	var code uint32
	limit := min(h.maxCodeLen, avail)
	for length := uint32(1); length <= limit; length++ {
		code = (code << 1) | uint32((buf>>(64-length))&1)
		count := h.codeCounts[length]
		firstCode := h.firstCodes[length]
		if code >= firstCode && code-firstCode < count {
			return h.indexes[h.firstIndexes[length]+int(code-firstCode)], length, nil
		}
	}
	if limit < h.maxCodeLen {
		return 0, 0, errHuffmanOOB
	}
	return 0, 0, errHuffmanInvalid
}
