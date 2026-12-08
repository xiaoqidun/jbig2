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
	"errors"
	"math/bits"
	"sync"
)

// defaultAValue 算术编码区间寄存器A的初始值及归一化阈值
const defaultAValue = 0x8000

// defaultAShifted 算术解码区间寄存器A左移16位后的初始值及归一化阈值
const defaultAShifted = defaultAValue << 16

// maxIaidCodeLen 符号标识算术解码器的最大编码位宽
const maxIaidCodeLen = 24

// arithDecodeState 概率估计值及合并MPS位的后继状态
type arithDecodeState struct {
	qe   uint32
	nmps uint8
	nlps uint8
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
	pos      uint32
	b        uint8
	c        uint32
	cLimit   uint32
	a        uint32
	ct       uint32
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

// 解码与编码复用的算术上下文对象池
var (
	arithCtx64KPool = sync.Pool{New: func() any { return new([65536]ArithCtx) }}
	arithCtx8KPool  = sync.Pool{New: func() any { return new([8192]ArithCtx) }}
	arithCtx1KPool  = sync.Pool{New: func() any { return new([1024]ArithCtx) }}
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

// arithDecodeStates 按概率状态和MPS位预计算的解码状态表
var arithDecodeStates = func() (table [256]arithDecodeState) {
	for state := range table {
		qe := kQeTable[state>>1]
		mps := uint8(state & 1)
		table[state] = arithDecodeState{uint32(qe.Qe), qe.NMPS<<1 | mps, qe.NLPS<<1 | mps}
		if qe.Switch {
			table[state].nlps ^= 1
		}
	}
	return
}()

// arithQeShifted 按概率状态和MPS位预计算的左移16位概率估计表
var arithQeShifted = func() (table [256]uint32) {
	for state := range table {
		table[state] = uint32(kQeTable[state>>1].Qe) << 16
	}
	return
}()

// kArithIntDecodeData 算术整数各数值范围的解码参数
var kArithIntDecodeData = []arithIntDecodeData{
	{2, 0}, {4, 4}, {6, 20}, {8, 84}, {12, 340}, {32, 4436},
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

// NewArithDecoder 创建算术解码器
// 入参: stream 位流
// 返回: *ArithDecoder 解码器
func NewArithDecoder(stream *BitStream) *ArithDecoder {
	ad := &ArithDecoder{}
	ad.reset(stream)
	return ad
}

// Decode 解码一个二进制符号并更新上下文
// 入参: cx 上下文
// 返回: int 解码后的位值
func (ad *ArithDecoder) Decode(cx *ArithCtx) int {
	a := ad.a - arithQeShifted[cx.state]
	if a <= ad.cLimit {
		bVal, _, _ := ad.decodeSlowReg(cx, a)
		return bVal
	}
	ad.a = a
	return int(cx.state & 1)
}

// IsComplete 是否因无输入数据而无法继续算术解码
// 不表示整个页面已完成解码
// 返回: bool 是否处于完成或空流状态
func (ad *ArithDecoder) IsComplete() bool {
	return ad.complete
}

// NewArithIntDecoder 创建算术整数解码器
// 返回: *ArithIntDecoder 解码器
func NewArithIntDecoder() *ArithIntDecoder {
	return &ArithIntDecoder{}
}

// Decode 解码算术整数
// 入参: decoder 算术解码器
// 返回: int32 整数值, bool 是否为有效数值，遇到OOB标志时返回0和false
func (aid *ArithIntDecoder) Decode(decoder *ArithDecoder) (int32, bool) {
	a, cLimit := decoder.a, decoder.cLimit
	prev := 1
	cx := &aid.iax[prev]
	a -= arithQeShifted[cx.state]
	var s int
	if a <= cLimit {
		s, a, cLimit = decoder.decodeSlowReg(cx, a)
	} else {
		s = int(cx.state & 1)
	}
	prev = (prev << 1) | s
	idx := len(kArithIntDecodeData) - 1
	for depth := 0; depth < idx; depth++ {
		cx = &aid.iax[prev]
		a -= arithQeShifted[cx.state]
		var d int
		if a <= cLimit {
			d, a, cLimit = decoder.decodeSlowReg(cx, a)
		} else {
			d = int(cx.state & 1)
		}
		prev = (prev << 1) | d
		if d == 0 {
			idx = depth
			break
		}
	}
	nTemp := 0
	for i := 0; i < kArithIntDecodeData[idx].nNeedBits; i++ {
		cx = &aid.iax[prev]
		a -= arithQeShifted[cx.state]
		var d int
		if a <= cLimit {
			d, a, cLimit = decoder.decodeSlowReg(cx, a)
		} else {
			d = int(cx.state & 1)
		}
		prev = (prev << 1) | d
		if prev >= 256 {
			prev = (prev & 511) | 256
		}
		nTemp = (nTemp << 1) | d
	}
	decoder.a = a
	val := kArithIntDecodeData[idx].nValue + int32(nTemp)
	if s == 1 && val > 0 {
		val = -val
	}
	if s == 1 && val == 0 {
		return 0, false
	}
	return val, true
}

// NewArithIaidDecoder 创建符号标识的算术解码器
// 入参: sbsymCodeLen 符号编码长度
// 返回: *ArithIaidDecoder 解码器, error 错误信息
func NewArithIaidDecoder(sbsymCodeLen uint8) (*ArithIaidDecoder, error) {
	if sbsymCodeLen > maxIaidCodeLen {
		return nil, errors.New("iaid code length exceeds limit")
	}
	return &ArithIaidDecoder{iaid: make([]ArithCtx, 1<<sbsymCodeLen), sbsymCodeLen: sbsymCodeLen}, nil
}

// Decode 解码符号标识
// 入参: decoder 算术解码器
// 返回: uint32 解码值, error 错误信息
func (aid *ArithIaidDecoder) Decode(decoder *ArithDecoder) (uint32, error) {
	if aid == nil || aid.sbsymCodeLen > maxIaidCodeLen || len(aid.iaid) < 1<<aid.sbsymCodeLen {
		return 0, errors.New("invalid iaid decoder")
	}
	a, cLimit := decoder.a, decoder.cLimit
	prev := 1
	for i := uint8(0); i < aid.sbsymCodeLen; i++ {
		cx := &aid.iaid[prev]
		a -= arithQeShifted[cx.state]
		var d int
		if a <= cLimit {
			d, a, cLimit = decoder.decodeSlowReg(cx, a)
		} else {
			d = int(cx.state & 1)
		}
		prev = (prev << 1) | d
	}
	decoder.a = a
	return uint32(prev - (1 << aid.sbsymCodeLen)), nil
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
	ad.c = (uint32(ad.b) ^ 0xff) << 16
	ad.byteIn()
	ad.c <<= 7
	ad.ct -= 7
	ad.cLimit = max(ad.c, defaultAShifted-1)
}

// decodeSlowReg 使用寄存器化的A值执行慢路径解码并返回更新后的寄存器状态
// 入参: cx 上下文, a 预减后的区间寄存器值
// 返回: int 解码位值, uint32 区间寄存器A, uint32 快速路径阈值
func (ad *ArithDecoder) decodeSlowReg(cx *ArithCtx, a uint32) (int, uint32, uint32) {
	c := ad.c
	ct := ad.ct
	qe := arithDecodeStates[cx.state]
	qeValue := qe.qe << 16
	mps := int(cx.state & 1)
	if c < a {
		if a < qeValue {
			mps ^= 1
			cx.state = qe.nlps
		} else {
			cx.state = qe.nmps
		}
	} else {
		c -= a
		if a < qeValue {
			cx.state = qe.nmps
		} else {
			mps ^= 1
			cx.state = qe.nlps
		}
		a = qeValue
	}
	shift := uint32(bits.LeadingZeros32(a))
	a <<= shift
	if shift <= ct {
		c <<= shift
		ct -= shift
	} else {
		c <<= ct
		shift -= ct
		c, ct = ad.renormBytes(c, shift)
	}
	cLimit := max(c, defaultAShifted-1)
	ad.a = a
	ad.c = c
	ad.ct = ct
	ad.cLimit = cLimit
	return mps, a, cLimit
}

// renormBytes 在寄存器内循环读取字节完成算术解码归一化
// 入参: c 当前码字寄存器, shift 剩余左移位数
// 返回: uint32 更新后的码字寄存器, uint32 剩余计数
func (ad *ArithDecoder) renormBytes(c, shift uint32) (uint32, uint32) {
	if ad.stream == nil {
		ad.b = 0xff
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
	streamUpdated := false
	for {
		var ct uint32
		if b == 0xff {
			var b1 uint8 = 0xff
			if uint64(pos)+1 < uint64(size) {
				b1 = data[pos+1]
			}
			if b1 > 0x8f {
				ct = 8
			} else {
				pos++
				streamUpdated = true
				b = b1
				c = c + 0xfe00 - (uint32(b1) << 9)
				ct = 7
			}
		} else {
			if pos < size {
				pos++
			}
			streamUpdated = true
			if pos < size {
				b = data[pos]
			} else {
				b = 0xff
			}
			c = c + 0xff00 - (uint32(b) << 8)
			ct = 8
		}
		if shift <= ct {
			c <<= shift
			ct -= shift
			ad.pos = pos
			ad.b = b
			if streamUpdated {
				ad.stream.byteIdx = pos
				ad.stream.bitIdx = 0
			}
			return c, ct
		}
		c <<= ct
		shift -= ct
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
		ad.stream.byteIdx = ad.pos
		ad.stream.bitIdx = 0
		ad.b = b1
		ad.c = ad.c + 0xfe00 - (uint32(b1) << 9)
		ad.ct = 7
		return
	}
	if ad.pos < size {
		ad.pos++
	}
	ad.stream.byteIdx = ad.pos
	ad.stream.bitIdx = 0
	if ad.pos < size {
		ad.b = ad.data[ad.pos]
	} else {
		ad.b = 0xff
	}
	ad.c = ad.c + 0xff00 - (uint32(ad.b) << 8)
	ad.ct = 8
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

// acquireArithCtx 从对象池获取已清零的算术上下文切片
// 入参: size 上下文长度
// 返回: []ArithCtx 上下文切片, any 归还凭证
func acquireArithCtx(size int) ([]ArithCtx, any) {
	switch size {
	case 65536:
		p := arithCtx64KPool.Get().(*[65536]ArithCtx)
		return p[:], p
	case 8192:
		p := arithCtx8KPool.Get().(*[8192]ArithCtx)
		return p[:], p
	case 1024:
		p := arithCtx1KPool.Get().(*[1024]ArithCtx)
		return p[:], p
	case 0:
		return nil, nil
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
