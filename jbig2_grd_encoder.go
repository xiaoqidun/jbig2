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
	"bytes"
	"context"
	"encoding/binary"
	"image"
)

// encodedPage 已编码的单页数据
type encodedPage struct {
	width       int32
	height      int32
	resolutionX uint32
	resolutionY uint32
	data        []byte
}

// prepareEncodedPage 准备页面并在写入前完成编码
// 入参: ctx 取消上下文, src 图像, opts 编码参数, number 页号, endPage 是否包含页结束段
// 返回: *encodedPage 页面数据, error 错误信息
func prepareEncodedPage(ctx context.Context, src image.Image, opts *Options, number uint32, endPage bool) (*encodedPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options := normalizeEncodeOptions(opts)
	headerSize := uint64(11)
	if number > 255 {
		headerSize = 14
	}
	overhead := 19 + 26 + headerSize*2
	if endPage {
		overhead += headerSize
	}
	if options.MaxPageBytes <= overhead {
		return nil, ErrLimitExceeded
	}
	img, owned, err := packEncodeImage(ctx, src, options.MaxPixels)
	if err != nil {
		return nil, err
	}
	if owned {
		defer releasePooledImage(img)
	}
	data, err := encodeGenericRegion(ctx, img, int(options.MaxPageBytes-overhead))
	if err != nil {
		return nil, err
	}
	return &encodedPage{
		width:       img.width,
		height:      img.height,
		resolutionX: options.ResolutionX,
		resolutionY: options.ResolutionY,
		data:        data,
	}, nil
}

// encodeGenericRegion 使用模板0和典型行预测编码通用区域
// 入参: ctx 取消上下文, img 打包位图, limit 最大编码字节数
// 返回: []byte 算术编码数据, error 错误信息
func encodeGenericRegion(ctx context.Context, img *Image, limit int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	contexts, pooled := acquireArithCtx(1 << 16)
	defer releaseArithCtx(pooled)
	ctxArr := (*[65536]ArithCtx)(contexts)
	rawBytes := int64(img.stride) * int64(img.height)
	initialCap := int(min(int64(limit), max(int64(256), min(rawBytes>>4, int64(1<<20)))))
	encoder := newArithEncoderWithCap(limit, initialCap)
	a, c, ct := encoder.a, encoder.c, encoder.ct
	var ltp uint8
	for y := int32(0); y < img.height; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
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
		ltpQe := arithQe[ltpState]
		a -= ltpQe
		if ltpBit == ltpState&1 && a >= defaultAValue {
			c += ltpQe
		} else {
			a, c, ct = encoder.encodeSlowReg(ltpCx, ltpBit, a, c, ct)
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
						if state0 := ctxArr[0].state; state0&1 == 0 {
							if delta := arithQe[state0] << 6; a >= defaultAValue+delta {
								a -= delta
								c += delta
								idx += 8
								continue
							}
						}
					} else if context == 0xffff && (w0&w1&w2) == ^uint64(0) {
						if state1 := ctxArr[0xffff].state; state1&1 != 0 {
							if delta := arithQe[state1] << 6; a >= defaultAValue+delta {
								a -= delta
								c += delta
								idx += 8
								continue
							}
						}
					}
					for range 8 {
						if uint64(context)|((w0|w1|w2)>>56) == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 {
								if delta := arithQe[state0] << 3; a >= defaultAValue+delta {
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
								if delta := arithQe[state1] << 3; a >= defaultAValue+delta {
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
							qe := arithQe[st]
							nextCtx := (context<<1)&0xf7ee | uint32(bit) | uint32(w1>>63)<<4 | uint32(w2>>63)<<11
							w0 <<= 1
							w1 <<= 1
							w2 <<= 1
							a -= qe
							if a>>15 > uint32(bit^(st&1)) {
								c += qe
							} else {
								a, c, ct = encoder.encodeSlowReg(cx, bit, a, c, ct)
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
							if delta := arithQe[state0] << 3; a >= defaultAValue+delta {
								a -= delta
								c += delta
								idx++
								continue
							}
						}
					} else if context == 0xffff && pixels == 0xff && (window1&window2)&0xff00 == 0xff00 {
						if state1 := ctxArr[0xffff].state; state1&1 != 0 {
							if delta := arithQe[state1] << 3; a >= defaultAValue+delta {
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
						qe := arithQe[st]
						nextCtx := (context<<1)&0xf7ee | uint32(bit) | uint32(window1>>15)<<4 | uint32(window2>>15)<<11
						pixels <<= 1
						window1 <<= 1
						window2 <<= 1
						a -= qe
						if a>>15 > uint32(bit^(st&1)) {
							c += qe
						} else {
							a, c, ct = encoder.encodeSlowReg(cx, bit, a, c, ct)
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
			qe := arithQe[st]
			a -= qe
			if a>>15 > (bit ^ uint32(st&1)) {
				c += qe
			} else {
				a, c, ct = encoder.encodeSlowReg(cx, uint8(bit), a, c, ct)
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
