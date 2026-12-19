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

import "math/bits"

// arithQe 按概率状态和MPS位预计算的概率估计表
var arithQe = func() (table [256]uint32) {
	for state := range table {
		table[state] = uint32(kQeTable[state>>1].Qe)
	}
	return
}()

// arithEncoder 算术编码寄存器与输出缓冲
type arithEncoder struct {
	a       uint32
	c       uint32
	ct      uint
	b       byte
	started bool
	data    []byte
	limit   int
	err     error
}

// newArithEncoderWithCap 创建带预分配输出容量的算术编码器
// 入参: limit 最大输出字节数, initialCap 初始缓冲容量
// 返回: *arithEncoder 算术编码器
func newArithEncoderWithCap(limit, initialCap int) *arithEncoder {
	var data []byte
	if initialCap > limit {
		initialCap = limit
	}
	if initialCap > 0 {
		data = make([]byte, 0, initialCap)
	}
	return &arithEncoder{a: defaultAValue, ct: 12, data: data, limit: limit}
}

// encodeSlowReg 使用寄存器化状态执行慢路径编码并返回更新后的寄存器
// 入参: cx 上下文, bit 像素位, a 预减后的区间宽度, c 码字寄存器, ct 剩余移位计数
// 返回: uint32 区间宽度, uint32 码字寄存器, uint 剩余移位计数
func (e *arithEncoder) encodeSlowReg(cx *ArithCtx, bit uint8, a, c uint32, ct uint) (uint32, uint32, uint) {
	st := cx.state
	packed := arithDecodeStates[st]
	qe := uint32(packed >> 48)
	lps := bit ^ (st & 1)
	if (lps != 0) == (a < qe) {
		c += qe
	} else {
		a = qe
	}
	cx.state = uint8(packed >> (uint(lps) << 3))
	shift := uint(bits.LeadingZeros32(a) - 16)
	a <<= shift
	if shift < ct {
		return a, c << shift, ct - shift
	}
	c, ct = e.renormBytes(c, ct, shift)
	return a, c, ct
}

// renormBytes 批量写出码字节并完成算术编码归一化
// 入参: c 码字寄存器, ct 剩余移位计数, shift 待左移位数
// 返回: uint32 码字寄存器, uint 剩余移位计数
func (e *arithEncoder) renormBytes(c uint32, ct, shift uint) (uint32, uint) {
	b := e.b
	started := e.started
	for shift >= ct {
		c <<= ct
		shift -= ct
		if b != 0xff && c&0x08000000 != 0 {
			b++
			c &= 0x07ffffff
		}
		if started {
			e.appendByte(b)
		}
		started = true
		if b == 0xff {
			b = byte(c >> 20)
			c &= 0x000fffff
			ct = 7
		} else {
			b = byte(c >> 19)
			c &= 0x0007ffff
			ct = 8
		}
	}
	e.b = b
	e.started = started
	if shift > 0 {
		c <<= shift
		ct -= shift
	}
	return c, ct
}

// byteOut 写出码字节并处理进位与位填充
func (e *arithEncoder) byteOut() {
	if e.b != 0xff && e.c&0x08000000 != 0 {
		e.b++
		e.c &= 0x07ffffff
	}
	if e.started {
		e.appendByte(e.b)
	}
	e.started = true
	if e.b == 0xff {
		e.b = byte(e.c >> 20)
		e.c &= 0x000fffff
		e.ct = 7
	} else {
		e.b = byte(e.c >> 19)
		e.c &= 0x0007ffff
		e.ct = 8
	}
}

// appendByte 在输出长度限制内追加一个字节
// 入参: value 字节值
func (e *arithEncoder) appendByte(value byte) {
	if e.err != nil {
		return
	}
	if len(e.data) >= e.limit {
		e.err = ErrLimitExceeded
		return
	}
	if len(e.data) == cap(e.data) {
		size := cap(e.data) + min(max(256, cap(e.data)), e.limit-cap(e.data))
		data := make([]byte, len(e.data), size)
		copy(data, e.data)
		e.data = data
	}
	e.data = append(e.data, value)
}

// finish 完成算术编码并写入终止标记
// 返回: []byte 编码数据, error 错误信息
func (e *arithEncoder) finish() ([]byte, error) {
	end := e.c + e.a
	e.c |= 0xffff
	if e.c >= end {
		e.c -= 0x8000
	}
	e.c <<= e.ct
	e.byteOut()
	e.c <<= e.ct
	e.byteOut()
	e.appendByte(e.b)
	if e.b != 0xff {
		e.appendByte(0xff)
	}
	e.appendByte(0xac)
	if e.err != nil {
		return nil, e.err
	}
	return e.data, nil
}
