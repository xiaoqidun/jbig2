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

import "sync/atomic"

// arithSharedQuotaBatch 定义并发条带算术编码向共享原子剩余配额批量刷新的字节步长
const arithSharedQuotaBatch = 1024

// arithQeRecip 47个概率估计值对应的31位定点乘法倒数表
var arithQeRecip = func() (table [47]uint32) {
	for i := range table {
		qe := uint64(kQeTable[i].Qe)
		table[i] = uint32(((uint64(1) << 31) + qe - 1) / qe)
	}
	return
}()

// arithEncoder 算术编码寄存器与输出缓冲
type arithEncoder struct {
	a             uint32
	c             uint32
	ct            uint
	b             byte
	started       bool
	data          []byte
	limit         int
	sharedRem     *atomic.Int64
	sharedPending int
	err           error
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

// newArithEncoderWithBuf 使用已有输出缓冲初始化算术编码器
// 入参: limit 最大输出字节数, buf 复用的底层字节切片
// 返回: *arithEncoder 算术编码器
func newArithEncoderWithBuf(limit int, buf []byte) *arithEncoder {
	return &arithEncoder{a: defaultAValue, ct: 12, data: buf[:0], limit: limit}
}

// encodeSlowReg 使用寄存器化状态与单表预计算移位量执行慢路径编码并返回更新后的寄存器
// 入参: cx 上下文, st 上下文原状态, bit 像素位, a 预减后的区间宽度, c 码字寄存器, ct 剩余移位计数
// 返回: uint32 区间宽度, uint32 码字寄存器, uint 剩余移位计数
func (e *arithEncoder) encodeSlowReg(cx *ArithCtx, st uint8, bit uint8, a, c uint32, ct uint) (uint32, uint32, uint) {
	packed := arithStates[st]
	qe := uint32(packed) >> 16
	lps := bit ^ (st & 1)
	cx.state = uint8(packed >> (32 + uint(lps)<<3))
	var shift uint
	if (lps != 0) == (a < qe) {
		c += qe
		shift = uint(2 - (a >> 14))
		a <<= shift & 15
	} else {
		shift = uint(packed >> 48)
		a = qe << (shift & 15)
	}
	if shift < ct {
		return a, c << (shift & 15), ct - shift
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

// flushSharedQuota 将局部累计编码字节数刷入共享原子配额并检测是否超限
// 返回: bool 是否仍在配额内
func (e *arithEncoder) flushSharedQuota() bool {
	if e.sharedRem == nil || e.sharedPending == 0 {
		return e.sharedRem == nil || e.sharedRem.Load() >= 0
	}
	rem := e.sharedRem.Add(-int64(e.sharedPending))
	e.sharedPending = 0
	if rem < 0 {
		e.err = ErrLimitExceeded
		return false
	}
	return true
}

// appendByte 在输出长度限制及共享配额内追加一个字节
// 入参: value 字节值
func (e *arithEncoder) appendByte(value byte) {
	if e.err != nil {
		return
	}
	if len(e.data) >= e.limit {
		e.err = ErrLimitExceeded
		return
	}
	if e.sharedRem != nil {
		e.sharedPending++
		if e.sharedPending >= arithSharedQuotaBatch && !e.flushSharedQuota() {
			return
		}
	}
	if len(e.data) == cap(e.data) {
		growRoom := e.limit - cap(e.data)
		if e.sharedRem != nil {
			if !e.flushSharedQuota() {
				return
			}
			rem := e.sharedRem.Load()
			if rem < 0 {
				e.err = ErrLimitExceeded
				return
			}
			growRoom = min(growRoom, max(1, int(rem)))
		}
		size := cap(e.data) + min(max(256, cap(e.data)), growRoom)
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
	e.flushSharedQuota()
	if e.err != nil {
		return nil, e.err
	}
	return e.data, nil
}
