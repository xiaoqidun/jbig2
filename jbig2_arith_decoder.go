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
	"errors"
	"math"
	"math/bits"
	"sync"
)

// defaultAValue 算术编码区间寄存器A的初始值及归一化阈值
const defaultAValue = 0x8000

// defaultAShifted 算术解码区间寄存器A左移16位后的初始值及归一化阈值
const defaultAShifted = defaultAValue << 16

// maxPooledIaidSize 符号标识解码器切片池化上限
const maxPooledIaidSize = 65536

// 解码与编码复用的算术上下文及整数解码器对象池
var (
	arithCtx64KPool = sync.Pool{New: func() any { return new([65536]ArithCtx) }}
	arithCtx8KPool  = sync.Pool{New: func() any { return new([8192]ArithCtx) }}
	arithCtx1KPool  = sync.Pool{New: func() any { return new([1024]ArithCtx) }}
	sddArithIntPool = sync.Pool{New: func() any { return new(sddArithIntDecoders) }}
	trdArithIntPool = sync.Pool{New: func() any { return new(trdArithIntDecoders) }}
)

// kQeTable 算术编码的概率估计及状态转移表
var kQeTable = [128]ArithQe{
	{0x5601, 1, 1, true}, {0x3401, 2, 6, false}, {0x1801, 3, 9, false},
	{0x0AC1, 4, 12, false}, {0x0521, 5, 29, false}, {0x0221, 38, 33, false},
	{0x5601, 7, 6, true}, {0x5401, 8, 14, false}, {0x4801, 9, 14, false},
	{0x3801, 10, 14, false}, {0x3001, 11, 17, false}, {0x2401, 12, 18, false},
	{0x1C01, 13, 20, false}, {0x1601, 29, 21, false}, {0x5601, 15, 14, true},
	{0x5401, 16, 14, false}, {0x5101, 17, 15, false}, {0x4801, 18, 16, false},
	{0x3801, 19, 17, false}, {0x3401, 20, 18, false}, {0x3001, 21, 19, false},
	{0x2801, 22, 19, false}, {0x2401, 23, 20, false}, {0x2201, 24, 21, false},
	{0x1C01, 25, 22, false}, {0x1801, 26, 23, false}, {0x1601, 27, 24, false},
	{0x1401, 28, 25, false}, {0x1201, 29, 26, false}, {0x1101, 30, 27, false},
	{0x0AC1, 31, 28, false}, {0x09C1, 32, 29, false}, {0x08A1, 33, 30, false},
	{0x0521, 34, 31, false}, {0x0441, 35, 32, false}, {0x02A1, 36, 33, false},
	{0x0221, 37, 34, false}, {0x0141, 38, 35, false}, {0x0111, 39, 36, false},
	{0x0085, 40, 37, false}, {0x0049, 41, 38, false}, {0x0025, 42, 39, false},
	{0x0015, 43, 40, false}, {0x0009, 44, 41, false}, {0x0005, 45, 42, false},
	{0x0001, 45, 43, false}, {0x5601, 46, 46, false},
}

// arithStates 按概率状态和MPS位预计算的64位单次访存状态与归一化表
var arithStates = func() (table [256]uint64) {
	for state := range table {
		qe := kQeTable[state>>1]
		mps := uint8(state & 1)
		nmps := qe.NMPS<<1 | mps
		nlps := qe.NLPS<<1 | mps
		if qe.Switch {
			nlps ^= 1
		}
		var qeShift uint8
		if qe.Qe != 0 {
			qeShift = uint8(bits.LeadingZeros16(qe.Qe))
		}
		table[state] = uint64(qeShift)<<48 | uint64(nlps)<<40 | uint64(nmps)<<32 | uint64(qe.Qe)<<16
	}
	return
}()

// kArithIntDecodeData 算术整数各数值范围的解码参数
var kArithIntDecodeData = []arithIntDecodeData{
	{2, 0}, {4, 4}, {6, 20}, {8, 84}, {12, 340}, {32, 4436},
}

// arithIntDecodeData 算术整数各数值范围的位数与基值
type arithIntDecodeData struct {
	nNeedBits int
	nValue    int32
}

// ArithQe 算术编码的概率估计值及状态转移参数
type ArithQe struct {
	Qe     uint16
	NMPS   uint8
	NLPS   uint8
	Switch bool
}

// ArithCtx 算术编解码的概率状态与MPS位
type ArithCtx struct {
	state uint8
}

// ArithDecoder 算术解码器
type ArithDecoder struct {
	stream   *BitStream
	data     []byte
	c        uint64
	pos      uint32
	cLimit   uint32
	a        uint32
	ct       uint32
	b        uint8
	complete bool
}

// ArithIntDecoder 算术整数解码器
type ArithIntDecoder struct {
	iax [512]ArithCtx
}

// ArithIaidDecoder 符号标识的算术解码器
type ArithIaidDecoder struct {
	iaid         []ArithCtx
	sbsymCodeLen uint8
}

// sddArithIntDecoders 符号字典解码复用的扁平算术整数解码器组
type sddArithIntDecoders struct {
	iadh  ArithIntDecoder
	iadw  ArithIntDecoder
	iaai  ArithIntDecoder
	iardx ArithIntDecoder
	iardy ArithIntDecoder
	iaex  ArithIntDecoder
	iadt  ArithIntDecoder
	iafs  ArithIntDecoder
	iads  ArithIntDecoder
	iait  ArithIntDecoder
	iari  ArithIntDecoder
	iardw ArithIntDecoder
	iardh ArithIntDecoder
	iaid  ArithIaidDecoder
}

// trdArithIntDecoders 文本区域解码复用的扁平算术整数解码器组
type trdArithIntDecoders struct {
	iadt  ArithIntDecoder
	iafs  ArithIntDecoder
	iads  ArithIntDecoder
	iait  ArithIntDecoder
	iari  ArithIntDecoder
	iardw ArithIntDecoder
	iardh ArithIntDecoder
	iardx ArithIntDecoder
	iardy ArithIntDecoder
	iaid  ArithIaidDecoder
}

// NewArithDecoder 创建算术解码器
// 入参: stream 位流
// 返回: *ArithDecoder 解码器
func NewArithDecoder(stream *BitStream) *ArithDecoder {
	ad := &ArithDecoder{}
	ad.reset(stream)
	return ad
}

// NewArithIntDecoder 创建算术整数解码器
// 返回: *ArithIntDecoder 解码器
func NewArithIntDecoder() *ArithIntDecoder {
	return &ArithIntDecoder{}
}

// validIaidCodeLen 检查符号标识编码位宽是否在32位符号索引及平台切片长度范围内
// 入参: codeLen 符号编码位宽
// 返回: bool 是否不溢出
func validIaidCodeLen(codeLen uint8) bool {
	return codeLen <= 32 && (uint64(1)<<codeLen) <= uint64(math.MaxInt)
}

// NewArithIaidDecoder 创建符号标识的算术解码器
// 入参: sbsymCodeLen 符号编码长度
// 返回: *ArithIaidDecoder 解码器, error 错误信息
func NewArithIaidDecoder(sbsymCodeLen uint8) (*ArithIaidDecoder, error) {
	if !validIaidCodeLen(sbsymCodeLen) {
		return nil, errors.New("iaid code length overflow")
	}
	return &ArithIaidDecoder{iaid: make([]ArithCtx, 1<<sbsymCodeLen), sbsymCodeLen: sbsymCodeLen}, nil
}

// arithStep 在区间低于快速阈值时更新概率状态并返回归一化前的区间A、码字C及无LZCNT移位量
// 入参: cx 上下文, st 上下文原状态, packed 打包状态表项, a 预减后的区间寄存器值, c 码字寄存器值
// 返回: int 解码位值, uint32 区间寄存器A, uint64 扣除后的码字C, uint32 需左移位数
func arithStep(cx *ArithCtx, st uint8, packed uint64, a uint32, c uint64) (int, uint32, uint64, uint32) {
	qe := uint32(packed)
	a64 := uint64(a) << 32
	cGeA := c >= a64
	var diff uint8
	if cGeA != (a < qe) {
		diff = 1
	}
	shift := 2 - a>>30
	if cGeA {
		c -= a64
		a = qe
	}
	if cGeA {
		shift = uint32(packed >> 48)
	}
	cx.state = uint8(packed >> (32 + diff<<3))
	return int(st&1 ^ diff), a, c, shift
}

// advancePastArithTerminator 将位流定位到算术编码终止标记之后
// 入参: stream 位流
func advancePastArithTerminator(stream *BitStream) {
	stream.AlignByte()
	rem := stream.GetPointer()
	for i := 0; i+1 < len(rem); i++ {
		if rem[i] == 0xff && rem[i+1] > 0x8f {
			stream.AddOffset(uint32(i + 2))
			return
		}
	}
	stream.AddOffset(2)
}

// acquireArithCtx 按模板上下文上限从分桶对象池获取已清零的算术上下文切片
// 入参: size 上下文长度
// 返回: []ArithCtx 上下文切片, any 归还凭证
func acquireArithCtx(size int) ([]ArithCtx, any) {
	switch {
	case size <= 0:
		return nil, nil
	case size <= 1024:
		p := arithCtx1KPool.Get().(*[1024]ArithCtx)
		return p[:size], p
	case size <= 8192:
		p := arithCtx8KPool.Get().(*[8192]ArithCtx)
		return p[:size], p
	case size <= 65536:
		p := arithCtx64KPool.Get().(*[65536]ArithCtx)
		return p[:size], p
	default:
		return make([]ArithCtx, size), nil
	}
}

// releaseArithCtx 清空算术上下文并归还对象池
// 入参: pooled 归还凭证
func releaseArithCtx(pooled any) {
	switch p := pooled.(type) {
	case *[65536]ArithCtx:
		clear(p[:])
		arithCtx64KPool.Put(p)
	case *[8192]ArithCtx:
		clear(p[:])
		arithCtx8KPool.Put(p)
	case *[1024]ArithCtx:
		clear(p[:])
		arithCtx1KPool.Put(p)
	}
}

// acquireSDDArithIntDecoders 从对象池获取已清零的符号字典算术整数解码器组
// 返回: *sddArithIntDecoders 整数解码器组
func acquireSDDArithIntDecoders() *sddArithIntDecoders {
	return sddArithIntPool.Get().(*sddArithIntDecoders)
}

// releaseSDDArithIntDecoders 清空符号字典算术整数解码器组并归还对象池
// 入参: dec 整数解码器组
func releaseSDDArithIntDecoders(dec *sddArithIntDecoders) {
	iaid := dec.iaid.iaid
	if cap(iaid) <= maxPooledIaidSize {
		clear(iaid)
	} else {
		iaid = nil
	}
	*dec = sddArithIntDecoders{}
	dec.iaid.iaid = iaid
	sddArithIntPool.Put(dec)
}

// acquireTRDArithIntDecoders 从对象池获取已清零的文本区域算术整数解码器组
// 返回: *trdArithIntDecoders 整数解码器组
func acquireTRDArithIntDecoders() *trdArithIntDecoders {
	return trdArithIntPool.Get().(*trdArithIntDecoders)
}

// releaseTRDArithIntDecoders 清空文本区域算术整数解码器组并归还对象池
// 入参: dec 整数解码器组
func releaseTRDArithIntDecoders(dec *trdArithIntDecoders) {
	iaid := dec.iaid.iaid
	if cap(iaid) <= maxPooledIaidSize {
		clear(iaid)
	} else {
		iaid = nil
	}
	*dec = trdArithIntDecoders{}
	dec.iaid.iaid = iaid
	trdArithIntPool.Put(dec)
}

// DecodeNLPS 返回当前低概率符号并转移到对应的后继状态
// 入参: qe 概率估计及状态转移参数
// 返回: int 解码值
func (c *ArithCtx) DecodeNLPS(qe ArithQe) int {
	mps := c.state & 1
	d := int(mps ^ 1)
	if qe.Switch {
		mps ^= 1
	}
	c.state = qe.NLPS<<1 | mps
	return d
}

// DecodeNMPS 返回当前高概率符号并转移到对应的后继状态
// 入参: qe 概率估计及状态转移参数
// 返回: int 解码值
func (c *ArithCtx) DecodeNMPS(qe ArithQe) int {
	mps := c.state & 1
	c.state = qe.NMPS<<1 | mps
	return int(mps)
}

// MPS 获取当前高概率符号
// 返回: int 符号值，取值为0或1
func (c *ArithCtx) MPS() int {
	return int(c.state & 1)
}

// I 获取当前概率状态索引
// 返回: uint8 状态索引
func (c *ArithCtx) I() uint8 {
	return c.state >> 1
}

// Decode 解码一个二进制符号并更新上下文
// 入参: cx 上下文
// 返回: int 解码后的位值
func (ad *ArithDecoder) Decode(cx *ArithCtx) int {
	st := cx.state
	a := ad.a - uint32(arithStates[st])
	if a <= ad.cLimit {
		bVal, na, c, shift := arithStep(cx, st, arithStates[st], a, ad.c)
		s := shift & 15
		na <<= s
		ct := ad.ct
		if shift <= ct {
			c <<= s
			ct -= shift
		} else {
			c, ct = ad.renormBytes(c, ct, shift)
		}
		ad.saveRegs(na, c, ct, max(uint32(c>>32), defaultAShifted-1))
		return bVal
	}
	ad.a = a
	return int(st & 1)
}

// IsComplete 是否因无输入数据而无法继续算术解码
// 不表示整个页面已完成解码
// 返回: bool 是否处于完成或空流状态
func (ad *ArithDecoder) IsComplete() bool {
	return ad.complete
}

// saveRegs 将循环内寄存器化的算术解码状态写回解码器结构体
// 入参: a 区间寄存器, c 码字寄存器, ct 剩余可用位数, cLimit 快速路径阈值
func (ad *ArithDecoder) saveRegs(a uint32, c uint64, ct, cLimit uint32) {
	ad.a = a
	ad.c = c
	ad.ct = ct
	ad.cLimit = cLimit
}

// streamPos 计算与逐字节规范等价的当前位流字节偏移
// 返回: uint32 位流字节偏移
func (ad *ArithDecoder) streamPos() uint32 {
	return ad.pos - (ad.ct >> 3)
}

// syncStream 将算术解码器缓存的字节位置写回底层位流
func (ad *ArithDecoder) syncStream() {
	if ad != nil && ad.stream != nil && !ad.complete {
		pos := ad.streamPos()
		if ad.stream.byteIdx < pos {
			ad.stream.byteIdx = pos
			ad.stream.bitIdx = 0
		}
	}
}

// reset 重置算术解码器状态并绑定新位流
// 入参: stream 位流
func (ad *ArithDecoder) reset(stream *BitStream) {
	*ad = ArithDecoder{stream: stream, a: defaultAShifted, cLimit: defaultAShifted - 1}
	if stream == nil || !stream.IsInBounds() {
		ad.complete = true
		return
	}
	ad.data = stream.data
	ad.pos = stream.byteIdx
	ad.b = ad.data[ad.pos]
	ad.c = uint64(ad.b^0xff) << 48
	ad.byteIn()
	ad.c <<= 7
	ad.ct -= 7
	size := uint32(len(ad.data))
	if ad.b != 0xff && ad.pos < size && size-ad.pos > 4 {
		inv := ^binary.BigEndian.Uint32(ad.data[ad.pos+1:])
		if (inv-0x01010101)&^inv&0x80808080 == 0 {
			ad.c |= uint64(inv) << (16 - ad.ct)
			ad.pos += 4
			ad.b = 0
			ad.ct += 32
		}
	}
	ad.cLimit = max(uint32(ad.c>>32), defaultAShifted-1)
}

// renormBytes 在64位码字寄存器内批量补充字节完成算术解码归一化
// 入参: c 当前码字寄存器, ct 剩余可用位数, shift 需左移位数
// 返回: uint64 更新后的码字寄存器, uint32 剩余可用位数
func (ad *ArithDecoder) renormBytes(c uint64, ct, shift uint32) (uint64, uint32) {
	if ad.stream == nil {
		ad.b = 0xff
		c <<= ct
		shift -= ct
		for {
			if shift <= 8 {
				return c << shift, 8 - shift
			}
			c <<= 8
			shift -= 8
		}
	}
	data := ad.data
	size := uint32(len(data))
	pos := ad.pos
	b := ad.b
	if b != 0xff && pos < size && size-pos > 4 {
		inv := ^binary.BigEndian.Uint32(data[pos+1:])
		if (inv-0x01010101)&^inv&0x80808080 == 0 {
			ad.pos = pos + 4
			ad.b = 0
			c |= uint64(inv) << (16 - ct)
			return c << shift, ct + 32 - shift
		}
	}
	c <<= ct
	shift -= ct
	for {
		if b != 0xff && pos < size && size-pos > 4 {
			inv := ^binary.BigEndian.Uint32(data[pos+1:])
			if (inv-0x01010101)&^inv&0x80808080 == 0 {
				ad.pos = pos + 4
				ad.b = 0
				return (c | (uint64(inv) << 16)) << shift, 32 - shift
			}
		}
		var add uint32
		if b == 0xff {
			var b1 uint8 = 0xff
			if uint64(pos)+1 < uint64(size) {
				b1 = data[pos+1]
			}
			if b1 > 0x8f {
				add = 8
			} else {
				pos++
				b = b1
				c += uint64(uint32(0xfe00)-(uint32(b1)<<9)) << 32
				add = 7
			}
		} else {
			if pos < size {
				pos++
			}
			if pos < size {
				b = data[pos]
			} else {
				b = 0xff
			}
			c += uint64(b^0xff) << 40
			add = 8
		}
		if shift <= add {
			ad.pos = pos
			ad.b = b
			return c << shift, add - shift
		}
		c <<= add
		shift -= add
	}
}

// byteIn 补充算术码字，处理字节填充和终止标记
func (ad *ArithDecoder) byteIn() {
	if ad.stream == nil {
		ad.b = 0xff
		ad.ct = 8
		return
	}
	size := uint32(len(ad.data))
	if ad.b == 0xff {
		var b1 uint8 = 0xff
		if uint64(ad.pos)+1 < uint64(size) {
			b1 = ad.data[ad.pos+1]
		}
		if b1 > 0x8f {
			ad.ct = 8
			return
		}
		ad.pos++
		ad.b = b1
		ad.c += uint64(uint32(0xfe00)-(uint32(b1)<<9)) << 32
		ad.ct = 7
		return
	}
	if ad.pos < size {
		ad.pos++
	}
	if ad.pos < size {
		ad.b = ad.data[ad.pos]
	} else {
		ad.b = 0xff
	}
	ad.c += uint64(ad.b^0xff) << 40
	ad.ct = 8
}

// Decode 解码算术整数
// 入参: decoder 算术解码器
// 返回: int32 整数值, bool 是否为有效数值，遇到OOB标志时返回0和false
func (aid *ArithIntDecoder) Decode(decoder *ArithDecoder) (int32, bool) {
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	prev := 1
	cx := &aid.iax[prev]
	st := cx.state
	a -= uint32(arithStates[st])
	var s int
	if a <= cLimit {
		var shift uint32
		s, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
		a <<= shift & 15
		if shift <= ct {
			c <<= shift & 15
			ct -= shift
		} else {
			c, ct = decoder.renormBytes(c, ct, shift)
		}
		cLimit = max(uint32(c>>32), defaultAShifted-1)
	} else {
		s = int(st & 1)
	}
	prev = (prev << 1) | s
	idx := len(kArithIntDecodeData) - 1
	for depth := 0; depth < idx; depth++ {
		cx = &aid.iax[prev&511]
		st = cx.state
		a -= uint32(arithStates[st])
		var d int
		if a <= cLimit {
			var shift uint32
			d, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
			a <<= shift & 15
			if shift <= ct {
				c <<= shift & 15
				ct -= shift
			} else {
				c, ct = decoder.renormBytes(c, ct, shift)
			}
			cLimit = max(uint32(c>>32), defaultAShifted-1)
		} else {
			d = int(st & 1)
		}
		prev = (prev << 1) | d
		if d == 0 {
			idx = depth
			break
		}
	}
	nTemp := 0
	for i := 0; i < kArithIntDecodeData[idx].nNeedBits; i++ {
		cx = &aid.iax[prev&511]
		st = cx.state
		a -= uint32(arithStates[st])
		var d int
		if a <= cLimit {
			var shift uint32
			d, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
			a <<= shift & 15
			if shift <= ct {
				c <<= shift & 15
				ct -= shift
			} else {
				c, ct = decoder.renormBytes(c, ct, shift)
			}
			cLimit = max(uint32(c>>32), defaultAShifted-1)
		} else {
			d = int(st & 1)
		}
		prev = (prev << 1) | d
		if prev >= 256 {
			prev = (prev & 511) | 256
		}
		nTemp = (nTemp << 1) | d
	}
	decoder.saveRegs(a, c, ct, cLimit)
	val := kArithIntDecodeData[idx].nValue + int32(nTemp)
	if s == 1 && val > 0 {
		val = -val
	}
	if s == 1 && val == 0 {
		return 0, false
	}
	return val, true
}

// Decode 解码符号标识
// 入参: decoder 算术解码器
// 返回: uint32 解码值, error 错误信息
func (aid *ArithIaidDecoder) Decode(decoder *ArithDecoder) (uint32, error) {
	if aid == nil || !validIaidCodeLen(aid.sbsymCodeLen) || uint64(len(aid.iaid)) < uint64(1)<<aid.sbsymCodeLen {
		return 0, errors.New("invalid iaid decoder")
	}
	size := 1 << aid.sbsymCodeLen
	iaid := aid.iaid[:size]
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	var prev uint64 = 1
	for i := uint8(0); i < aid.sbsymCodeLen; i++ {
		cx := &iaid[prev]
		st := cx.state
		a -= uint32(arithStates[st])
		var d int
		if a <= cLimit {
			var shift uint32
			d, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
			a <<= shift & 15
			if shift <= ct {
				c <<= shift & 15
				ct -= shift
			} else {
				c, ct = decoder.renormBytes(c, ct, shift)
			}
			cLimit = max(uint32(c>>32), defaultAShifted-1)
		} else {
			d = int(st & 1)
		}
		prev = (prev << 1) | uint64(d)
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return uint32(prev - (uint64(1) << aid.sbsymCodeLen)), nil
}

// prepare 按编码位宽调整并复用符号标识解码器上下文切片
// 入参: codeLen 符号编码位宽
// 返回: error 错误信息
func (aid *ArithIaidDecoder) prepare(codeLen uint8) error {
	if !validIaidCodeLen(codeLen) {
		return errors.New("iaid code length overflow")
	}
	size := 1 << codeLen
	if cap(aid.iaid) < size {
		aid.iaid = make([]ArithCtx, size)
	} else {
		aid.iaid = aid.iaid[:size]
	}
	aid.sbsymCodeLen = codeLen
	return nil
}
