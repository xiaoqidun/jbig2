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
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"runtime"
	"sync"
	"sync/atomic"
)

// 单页多条带并行编码的确定性切分阈值常量
const (
	encodeMaxStripes       = 8
	encodeMinStripeHeight  = 256
	encodeMinParallelH     = 512
	encodeMinParallelPx    = 512 * 1024
	encodeMinStripePixels  = 256 * 1024
	encodeBlankSearchRange = 32
	encodeStripeBufMaxCap  = 256 * 1024
)

// encodeStripeBufPool 编码条带输出字节缓冲对象池
var encodeStripeBufPool sync.Pool

// encodedStripe 已编码的单条带通用区域数据
type encodedStripe struct {
	y      int32
	height int32
	data   []byte
}

// encodedPage 已编码的单页数据
type encodedPage struct {
	width       int32
	height      int32
	resolutionX uint32
	resolutionY uint32
	stripes     []encodedStripe
}

// encodeStripeRange 单个编码条带的纵向行区间
type encodeStripeRange struct {
	y      int32
	height int32
}

// acquireEncodeStripeBuf 获取指定下限容量的可复用条带输出缓冲
// 入参: wantCap 期望容量
// 返回: []byte 长度为0的字节切片
func acquireEncodeStripeBuf(wantCap int) []byte {
	if v := encodeStripeBufPool.Get(); v != nil {
		bp := v.(*[]byte)
		if cap(*bp) >= wantCap {
			return (*bp)[:0]
		}
		encodeStripeBufPool.Put(bp)
	}
	if wantCap <= 0 {
		return nil
	}
	return make([]byte, 0, wantCap)
}

// releaseEncodeStripeBuf 将有界容量以内的编码条带缓冲归还对象池
// 入参: buf 条带字节缓冲
func releaseEncodeStripeBuf(buf []byte) {
	if cap(buf) == 0 || cap(buf) > encodeStripeBufMaxCap {
		return
	}
	b := buf[:0]
	encodeStripeBufPool.Put(&b)
}

// isBlankGenericRow 检查一行有效像素是否全部为白色零值
// 入参: row 行数据, width 有效像素宽度
// 返回: bool 是否全白
func isBlankGenericRow(row []byte, width int32) bool {
	if row == nil {
		return true
	}
	fullBytes := int(width >> 3)
	idx := 0
	for ; idx+8 <= fullBytes; idx += 8 {
		if binary.LittleEndian.Uint64(row[idx:]) != 0 {
			return false
		}
	}
	for ; idx < fullBytes; idx++ {
		if row[idx] != 0 {
			return false
		}
	}
	if tailBits := uint(width & 7); tailBits != 0 {
		tailMask := byte(0xff << (8 - tailBits))
		return row[fullBytes]&tailMask == 0
	}
	return true
}

// planEncodeStripes 按空白行优先或标准条带边界确定性切分单页通用区域
// 入参: img 打包位图
// 返回: []encodeStripeRange 条带行区间列表
func planEncodeStripes(img *Image) []encodeStripeRange {
	totalPixels := uint64(img.width) * uint64(img.height)
	if img.height < encodeMinParallelH || totalPixels < encodeMinParallelPx {
		return []encodeStripeRange{{y: 0, height: img.height}}
	}
	n := min(encodeMaxStripes, int(img.height/encodeMinStripeHeight))
	if byPx := int(totalPixels / encodeMinStripePixels); byPx < n {
		n = byPx
	}
	if n < 2 {
		return []encodeStripeRange{{y: 0, height: img.height}}
	}
	ranges := make([]encodeStripeRange, 0, n)
	prevY := int32(0)
	for k := 1; k < n; k++ {
		target := int32((int64(img.height) * int64(k)) / int64(n))
		lo := max(prevY+64, target-encodeBlankSearchRange)
		hi := min(img.height-64, target+encodeBlankSearchRange)
		splitY := target
		if lo <= hi {
			for delta := int32(0); delta <= encodeBlankSearchRange; delta++ {
				if cand := target + delta; cand >= lo && cand <= hi &&
					isBlankGenericRow(img.row(cand-1), img.width) &&
					isBlankGenericRow(img.row(cand-2), img.width) {
					splitY = cand
					break
				}
				if delta > 0 {
					if cand := target - delta; cand >= lo && cand <= hi &&
						isBlankGenericRow(img.row(cand-1), img.width) &&
						isBlankGenericRow(img.row(cand-2), img.width) {
						splitY = cand
						break
					}
				}
			}
		}
		ranges = append(ranges, encodeStripeRange{y: prevY, height: splitY - prevY})
		prevY = splitY
	}
	ranges = append(ranges, encodeStripeRange{y: prevY, height: img.height - prevY})
	return ranges
}

// prepareEncodedPage 准备页面并在写入前完成编码
// 入参: ctx 取消上下文, src 图像, opts 编码参数, number 页号, endPage 是否包含页结束段, parallelStripes 是否允许单页条带多核并行
// 返回: *encodedPage 页面数据, error 错误信息
func prepareEncodedPage(ctx context.Context, src image.Image, opts *Options, number uint32, endPage bool, parallelStripes bool) (*encodedPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options := normalizeEncodeOptions(opts)
	headerSize := uint64(11)
	if number > 255 {
		headerSize = 14
	}
	baseOverhead := 19 + headerSize
	if endPage {
		baseOverhead += headerSize
	}
	stripeOverhead := 26 + headerSize
	if options.MaxPageBytes <= baseOverhead+stripeOverhead {
		return nil, ErrLimitExceeded
	}
	img, owned, err := packEncodeImage(ctx, src, options.MaxPixels)
	if err != nil {
		return nil, err
	}
	if owned {
		defer releasePooledImage(img)
	}
	ranges := planEncodeStripes(img)
	totalOverhead := baseOverhead + uint64(len(ranges))*stripeOverhead
	if totalOverhead >= options.MaxPageBytes {
		ranges = []encodeStripeRange{{y: 0, height: img.height}}
		totalOverhead = baseOverhead + stripeOverhead
	}
	dataLimit := int(options.MaxPageBytes - totalOverhead)
	if len(ranges) == 1 {
		data, err := encodeGenericRegionPooled(ctx, img, dataLimit)
		if err != nil {
			return nil, err
		}
		return &encodedPage{
			width:       img.width,
			height:      img.height,
			resolutionX: options.ResolutionX,
			resolutionY: options.ResolutionY,
			stripes:     []encodedStripe{{y: 0, height: img.height, data: data}},
		}, nil
	}
	stripes := make([]encodedStripe, len(ranges))
	workers := 1
	if parallelStripes {
		workers = min(len(ranges), runtime.GOMAXPROCS(0))
	}
	stride := int(img.stride)
	if workers <= 1 {
		used := 0
		for i, r := range ranges {
			sub := Image{
				width:  img.width,
				height: r.height,
				stride: img.stride,
				data:   img.data[int(r.y)*stride : int(r.y+r.height)*stride],
			}
			data, err := encodeGenericRegionPooled(ctx, &sub, dataLimit-used)
			if err != nil {
				for j := 0; j < i; j++ {
					releaseEncodeStripeBuf(stripes[j].data)
				}
				return nil, err
			}
			used += len(data)
			stripes[i] = encodedStripe{y: r.y, height: r.height, data: data}
		}
	} else {
		var errs [encodeMaxStripes]error
		var nextIdx atomic.Int32
		var failed atomic.Bool
		var remaining atomic.Int64
		remaining.Store(int64(dataLimit))
		runWorker := func() {
			for {
				if failed.Load() || remaining.Load() < 0 {
					return
				}
				i := int(nextIdx.Add(1) - 1)
				if i >= len(ranges) {
					return
				}
				r := ranges[i]
				sub := Image{
					width:  img.width,
					height: r.height,
					stride: img.stride,
					data:   img.data[int(r.y)*stride : int(r.y+r.height)*stride],
				}
				data, err := encodeGenericRegionWithPool(ctx, &sub, dataLimit, true, &remaining, &failed)
				if err != nil {
					errs[i] = err
					failed.Store(true)
					return
				}
				stripes[i] = encodedStripe{y: r.y, height: r.height, data: data}
			}
		}
		var wg sync.WaitGroup
		wg.Add(workers - 1)
		for range workers - 1 {
			go func() {
				defer wg.Done()
				runWorker()
			}()
		}
		runWorker()
		wg.Wait()
		releaseAll := func() {
			for i := range stripes {
				releaseEncodeStripeBuf(stripes[i].data)
			}
		}
		if err := ctx.Err(); err != nil {
			releaseAll()
			return nil, err
		}
		used := 0
		for i := range ranges {
			if errs[i] != nil {
				releaseAll()
				return nil, errs[i]
			}
			used += len(stripes[i].data)
			if used > dataLimit {
				releaseAll()
				return nil, ErrLimitExceeded
			}
		}
	}
	return &encodedPage{
		width:       img.width,
		height:      img.height,
		resolutionX: options.ResolutionX,
		resolutionY: options.ResolutionY,
		stripes:     stripes,
	}, nil
}

// encodeGenericRegion 使用模板0和典型行预测编码通用区域
// 入参: ctx 取消上下文, img 打包位图, limit 最大编码字节数
// 返回: []byte 算术编码数据, error 错误信息
func encodeGenericRegion(ctx context.Context, img *Image, limit int) ([]byte, error) {
	return encodeGenericRegionWithPool(ctx, img, limit, false, nil, nil)
}

// encodeGenericRegionPooled 使用对象池复用的输出缓冲编码通用区域
// 入参: ctx 取消上下文, img 打包位图, limit 最大编码字节数
// 返回: []byte 算术编码数据, error 错误信息
func encodeGenericRegionPooled(ctx context.Context, img *Image, limit int) ([]byte, error) {
	return encodeGenericRegionWithPool(ctx, img, limit, true, nil, nil)
}

// encodeGenericRegionWithPool 使用模板0和典型行预测编码通用区域，支持复用缓冲及多条带共享字节配额早退
// 入参: ctx 取消上下文, img 打包位图, limit 最大编码字节数, usePool 是否从对象池借用输出缓冲, sharedRem 可选多条带共享剩余字节配额, failed 可选并发失败早退标记
// 返回: []byte 算术编码数据, error 错误信息
func encodeGenericRegionWithPool(ctx context.Context, img *Image, limit int, usePool bool, sharedRem *atomic.Int64, failed *atomic.Bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	effLimit := limit
	if sharedRem != nil {
		rem := sharedRem.Load()
		if rem <= 0 {
			return nil, ErrLimitExceeded
		}
		if rem < int64(effLimit) {
			effLimit = int(rem)
		}
	}
	contexts, pooled := acquireArithCtx(1 << 16)
	defer releaseArithCtx(pooled)
	ctxArr := (*[65536]ArithCtx)(contexts)
	rawBytes := int64(img.stride) * int64(img.height)
	initialCap := int(min(int64(effLimit), max(int64(256), min(rawBytes>>4, int64(1<<20)))))
	var encoder *arithEncoder
	if usePool {
		encoder = newArithEncoderWithBuf(limit, acquireEncodeStripeBuf(initialCap))
	} else {
		encoder = newArithEncoderWithCap(limit, initialCap)
	}
	encoder.sharedRem = sharedRem
	encodedOK := false
	defer func() {
		if usePool && !encodedOK {
			releaseEncodeStripeBuf(encoder.data)
		}
	}()
	a, c, ct := encoder.a, encoder.c, encoder.ct
	var ltp uint8
	for y := int32(0); y < img.height; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if failed != nil && failed.Load() {
				return nil, ErrLimitExceeded
			}
		}
		row := img.row(y)
		previous := img.row(y - 1)
		var predicted uint8
		if equalGenericRows(row, previous, img.width) {
			predicted = 1
		}
		ltpBit := predicted ^ ltp
		ltpCx := &ctxArr[0x9b25]
		ltpState := ltpCx.state
		ltpQe := uint32(arithStates[ltpState]) >> 16
		a -= ltpQe
		if ltpBit == ltpState&1 && a >= defaultAValue {
			c += ltpQe
		} else {
			a, c, ct = encoder.encodeSlowReg(ltpCx, ltpState, ltpBit, a, c, ct)
		}
		ltp = predicted
		if encoder.err != nil {
			return nil, encoder.err
		}
		if ltp != 0 {
			continue
		}
		older := img.row(y - 2)
		previousBits := getPixelFromRow(previous, 3, img.width) |
			getPixelFromRow(previous, 2, img.width)<<1 |
			getPixelFromRow(previous, 1, img.width)<<2 |
			getPixelFromRow(previous, 0, img.width)<<3
		olderBits := getPixelFromRow(older, 2, img.width) |
			getPixelFromRow(older, 1, img.width)<<1 |
			getPixelFromRow(older, 0, img.width)<<2
		context := previousBits<<4 | olderBits<<11
		interiorEnd := max(img.width-4, 0) &^ 7
		if previous == nil || older == nil {
			interiorEnd = 0
		}
		interiorBytes := int(interiorEnd >> 3)
		x := int32(0)
		if interiorBytes > 0 {
			r0 := row[:interiorBytes]
			r1 := previous[:interiorBytes+1]
			r2 := older[:interiorBytes+1]
			_ = r0[interiorBytes-1]
			_ = r1[interiorBytes]
			_ = r2[interiorBytes]
			idx := 0
			if interiorBytes >= 8 {
				cur1 := binary.BigEndian.Uint64(r1)
				cur2 := binary.BigEndian.Uint64(r2)
				for idx+8 <= interiorBytes {
					w0 := binary.BigEndian.Uint64(r0[idx:])
					var nextW1, nextW2, w1, w2 uint64
					if idx+16 <= interiorBytes {
						nextW1 = binary.BigEndian.Uint64(r1[idx+8:])
						nextW2 = binary.BigEndian.Uint64(r2[idx+8:])
						w1 = (cur1 << 4) | (nextW1 >> 60)
						w2 = (cur2 << 3) | (nextW2 >> 61)
					} else {
						w1 = (cur1 << 4) | uint64(r1[idx+8]>>4)
						w2 = (cur2 << 3) | uint64(r2[idx+8]>>5)
					}
					cur1 = nextW1
					cur2 = nextW2
					if uint64(context)|(w0|w1|w2) == 0 {
						runWords := uint32(1)
						idx += 8
						for idx+8 <= interiorBytes {
							nw0 := binary.BigEndian.Uint64(r0[idx:])
							var nn1, nn2, nw1, nw2 uint64
							if idx+16 <= interiorBytes {
								nn1 = binary.BigEndian.Uint64(r1[idx+8:])
								nn2 = binary.BigEndian.Uint64(r2[idx+8:])
								nw1 = (cur1 << 4) | (nn1 >> 60)
								nw2 = (cur2 << 3) | (nn2 >> 61)
							} else {
								nw1 = (cur1 << 4) | uint64(r1[idx+8]>>4)
								nw2 = (cur2 << 3) | uint64(r2[idx+8]>>5)
							}
							if (nw0 | nw1 | nw2) != 0 {
								break
							}
							cur1 = nn1
							cur2 = nn2
							idx += 8
							runWords++
						}
						cx0 := &ctxArr[0]
						rem := runWords << 6
						for rem > 0 {
							st0 := cx0.state
							qe0 := uint32(arithStates[st0]) >> 16
							if st0&1 == 0 {
								maxSkip := uint32((uint64(a-defaultAValue) * uint64(arithQeRecip[st0>>1])) >> 31)
								if maxSkip >= rem {
									delta := rem * qe0
									a -= delta
									c += delta
									break
								}
								if maxSkip > 0 {
									delta := maxSkip * qe0
									a -= delta
									c += delta
									rem -= maxSkip
								}
							}
							a -= qe0
							a, c, ct = encoder.encodeSlowReg(cx0, st0, 0, a, c, ct)
							rem--
						}
						continue
					}
					if context == 0xffff && (w0&w1&w2) == ^uint64(0) {
						runWords := uint32(1)
						idx += 8
						for idx+8 <= interiorBytes {
							nw0 := binary.BigEndian.Uint64(r0[idx:])
							var nn1, nn2, nw1, nw2 uint64
							if idx+16 <= interiorBytes {
								nn1 = binary.BigEndian.Uint64(r1[idx+8:])
								nn2 = binary.BigEndian.Uint64(r2[idx+8:])
								nw1 = (cur1 << 4) | (nn1 >> 60)
								nw2 = (cur2 << 3) | (nn2 >> 61)
							} else {
								nw1 = (cur1 << 4) | uint64(r1[idx+8]>>4)
								nw2 = (cur2 << 3) | uint64(r2[idx+8]>>5)
							}
							if (nw0 & nw1 & nw2) != ^uint64(0) {
								break
							}
							cur1 = nn1
							cur2 = nn2
							idx += 8
							runWords++
						}
						cx1 := &ctxArr[0xffff]
						rem := runWords << 6
						for rem > 0 {
							st1 := cx1.state
							qe1 := uint32(arithStates[st1]) >> 16
							if st1&1 != 0 {
								maxSkip := uint32((uint64(a-defaultAValue) * uint64(arithQeRecip[st1>>1])) >> 31)
								if maxSkip >= rem {
									delta := rem * qe1
									a -= delta
									c += delta
									break
								}
								if maxSkip > 0 {
									delta := maxSkip * qe1
									a -= delta
									c += delta
									rem -= maxSkip
								}
							}
							a -= qe1
							a, c, ct = encoder.encodeSlowReg(cx1, st1, 1, a, c, ct)
							rem--
						}
						continue
					}
					for range 8 {
						if uint64(context)|((w0|w1|w2)>>56) == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 {
								if delta := uint32(arithStates[state0]) >> 16 << 3; a >= defaultAValue+delta {
									a -= delta
									c += delta
									w0 <<= 8
									w1 <<= 8
									w2 <<= 8
									continue
								}
							}
						} else if context == 0xffff && (w0&w1&w2)>>56 == 0xff {
							if state1 := ctxArr[0xffff].state; state1&1 != 0 {
								if delta := uint32(arithStates[state1]) >> 16 << 3; a >= defaultAValue+delta {
									a -= delta
									c += delta
									w0 <<= 8
									w1 <<= 8
									w2 <<= 8
									continue
								}
							}
						}
						for range 8 {
							bit := uint8(w0 >> 63)
							cx := &ctxArr[uint16(context)]
							st := cx.state
							qe := uint32(arithStates[st]) >> 16
							nextCtx := (context<<1)&0xf7ee | uint32(bit) | uint32(w1>>63)<<4 | uint32(w2>>63)<<11
							w0 <<= 1
							w1 <<= 1
							w2 <<= 1
							a -= qe
							if a>>15 > uint32(bit^(st&1)) {
								c += qe
							} else {
								a, c, ct = encoder.encodeSlowReg(cx, st, bit, a, c, ct)
							}
							context = nextCtx
						}
					}
					idx += 8
				}
			}
			if idx < interiorBytes {
				b1 := r1[idx]
				b2 := r2[idx]
				for idx < interiorBytes {
					pixels := r0[idx]
					nb1 := r1[idx+1]
					nb2 := r2[idx+1]
					window1 := (uint16(b1)<<8 | uint16(nb1)) << 4
					window2 := (uint16(b2)<<8 | uint16(nb2)) << 3
					b1 = nb1
					b2 = nb2
					if context|uint32(pixels)|uint32((window1|window2)&0xff00) == 0 {
						if state0 := ctxArr[0].state; state0&1 == 0 {
							if delta := uint32(arithStates[state0]) >> 16 << 3; a >= defaultAValue+delta {
								a -= delta
								c += delta
								idx++
								continue
							}
						}
					} else if context == 0xffff && pixels == 0xff && (window1&window2)&0xff00 == 0xff00 {
						if state1 := ctxArr[0xffff].state; state1&1 != 0 {
							if delta := uint32(arithStates[state1]) >> 16 << 3; a >= defaultAValue+delta {
								a -= delta
								c += delta
								idx++
								continue
							}
						}
					}
					for range 8 {
						bit := pixels >> 7
						cx := &ctxArr[uint16(context)]
						st := cx.state
						qe := uint32(arithStates[st]) >> 16
						nextCtx := (context<<1)&0xf7ee | uint32(bit) | uint32(window1>>15)<<4 | uint32(window2>>15)<<11
						pixels <<= 1
						window1 <<= 1
						window2 <<= 1
						a -= qe
						if a>>15 > uint32(bit^(st&1)) {
							c += qe
						} else {
							a, c, ct = encoder.encodeSlowReg(cx, st, bit, a, c, ct)
						}
						context = nextCtx
					}
					idx++
				}
			}
			x = interiorEnd
		}
		for ; x < img.width; x++ {
			bit := getPixelFromRowUnchecked(row, x)
			cx := &ctxArr[uint16(context)]
			st := cx.state
			qe := uint32(arithStates[st]) >> 16
			a -= qe
			if a>>15 > (bit ^ uint32(st&1)) {
				c += qe
			} else {
				a, c, ct = encoder.encodeSlowReg(cx, st, uint8(bit), a, c, ct)
			}
			context = (context<<1)&0xf7ee | bit |
				getPixelFromRow(previous, x+4, img.width)<<4 | getPixelFromRow(older, x+3, img.width)<<11
		}
		if encoder.err != nil {
			return nil, encoder.err
		}
	}
	encoder.a = a
	encoder.c = c
	encoder.ct = ct
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := encoder.finish()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	encodedOK = true
	return data, nil
}

// equalGenericRows 比较两行的有效像素，缺失的上一行按全白处理
// 入参: row 当前行, previous 上一行, width 有效像素宽度
// 返回: bool 两行像素是否相同
func equalGenericRows(row, previous []byte, width int32) bool {
	fullBytes := width >> 3
	tailMask := byte(0xff << (8 - uint(width&7)))
	if previous == nil {
		for _, value := range row[:fullBytes] {
			if value != 0 {
				return false
			}
		}
		return tailMask == 0 || row[fullBytes]&tailMask == 0
	}
	return bytes.Equal(row[:fullBytes], previous[:fullBytes]) &&
		(tailMask == 0 || (row[fullBytes]^previous[fullBytes])&tailMask == 0)
}

// release 释放页面全部条带的池化输出缓冲
func (p *encodedPage) release() {
	if p == nil {
		return
	}
	for i := range p.stripes {
		releaseEncodeStripeBuf(p.stripes[i].data)
		p.stripes[i].data = nil
	}
}
