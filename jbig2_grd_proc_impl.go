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

import "encoding/binary"

// clampWindowRange 根据行偏移约束8像素对齐滑窗的安全水平区间
// 入参: start 起始列, end 结束列, dx 横向偏移, width 图像宽度, stride 行字节步长
// 返回: int32 约束后起始列, int32 约束后结束列
func clampWindowRange(start, end, dx, width, stride int32) (int32, int32) {
	if minW := (-dx + 7) &^ 7; minW > start {
		start = minW
	}
	maxW := min(int64(width)-int64(dx), (int64(stride)-1)*8-int64(dx)+7) &^ 7
	if maxW < int64(end) {
		end = int32(maxW)
	}
	return start, end
}

// loadRowWindow 从行切片加载从列x开始的8像素高位对齐窗口
// 入参: row 行数据, x 起始列
// 返回: uint16 高位对齐窗口
func loadRowWindow(row []byte, x int32) uint16 {
	idx := x >> 3
	return (uint16(row[idx])<<8 | uint16(row[idx+1])) << uint(x&7)
}

// decodeTemplate0Opt3 使用固定自适应像素位置解码模板0
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate0Opt3(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	if len(gbContexts) < 65536 {
		return JBig2SegmentError
	}
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	gbw := int32(g.GBW)
	if !hasSkip && gbw > 0 && gbw <= 56 && gbw == img.width && g.GBH <= uint32(img.height) &&
		cap(img.data) >= len(img.data)+imageTailPadding {
		return g.decodeTemplate0Opt3Narrow(state)
	}
	ctxArr := (*[65536]ArithCtx)(gbContexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &ctxArr[0x9b25]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row2 := img.row(h - 2)
		row1 := img.row(h - 1)
		row := img.row(h)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		line1 := getPixelFromRow(row2, 2, img.width)
		line1 |= getPixelFromRow(row2, 1, img.width) << 1
		line1 |= getPixelFromRow(row2, 0, img.width) << 2
		line2 := getPixelFromRow(row1, 2, img.width)
		line2 |= getPixelFromRow(row1, 1, img.width) << 1
		line2 |= getPixelFromRow(row1, 0, img.width) << 2
		context := line2<<5 | line1<<11
		interiorEnd := min(gbw, img.width-3) &^ 7
		if row1 == nil || row2 == nil {
			interiorEnd = 0
		} else if skipRow != nil {
			interiorEnd = min(interiorEnd, skipWidth&^7)
		}
		interiorBytes := interiorEnd >> 3
		w := int32(0)
		if skipRow == nil {
			if complete && interiorBytes > 0 {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			if interiorBytes > 0 {
				end := int(interiorBytes)
				r0 := row[:end]
				r1 := row1[:end+1]
				r2 := row2[:end+1]
				_ = r0[end-1]
				_ = r1[end]
				_ = r2[end]
				idx := 0
				if end >= 8 {
					cur1 := binary.BigEndian.Uint64(r1)
					cur2 := binary.BigEndian.Uint64(r2)
					for idx+8 <= end {
						var nextW1, nextW2, w1, w2 uint64
						if idx+16 <= end {
							nextW1 = binary.BigEndian.Uint64(r1[idx+8:])
							nextW2 = binary.BigEndian.Uint64(r2[idx+8:])
							w1 = (cur1 << 3) | (nextW1 >> 61)
							w2 = (cur2 << 3) | (nextW2 >> 61)
						} else {
							w1 = (cur1 << 3) | uint64(r1[idx+8]>>5)
							w2 = (cur2 << 3) | uint64(r2[idx+8]>>5)
						}
						cur1 = nextW1
						cur2 = nextW2
						if context == 0 && (w1|w2) == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state0>>1]))>>31) >> 6; maxWords > 0 {
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										nn2 := binary.BigEndian.Uint64(r2[idx+8:])
										if ((cur1|cur2)<<3)|((nn1|nn2)>>61) != 0 {
											break
										}
										cur1 = nn1
										cur2 = nn2
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if ((cur1|cur2)<<3)|uint64((r1[idx+8]|r2[idx+8])>>5) == 0 {
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state0])
									continue
								}
							}
						} else if context == 0xffef && (w1&w2) == ^uint64(0) {
							if state1 := ctxArr[0xffff].state; state1&1 != 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state1>>1]))>>31) >> 6; maxWords > 0 {
									binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										nn2 := binary.BigEndian.Uint64(r2[idx+8:])
										if ((cur1&cur2)<<3)|((nn1&nn2)>>61) != ^uint64(0) {
											break
										}
										binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
										cur1 = nn1
										cur2 = nn2
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if ((cur1&cur2)<<3)|uint64((r1[idx+8]&r2[idx+8])>>5) == ^uint64(0) {
											binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state1])
									continue
								}
							}
						}
						var outWord uint64
						for range 8 {
							if context == 0 && (w1|w2)>>56 == 0 {
								if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
									if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord <<= 8
										w1 <<= 8
										w2 <<= 8
										continue
									}
								}
							} else if context == 0xffef && (w1&w2)>>56 == 0xff {
								if state1 := ctxArr[0xffff].state; state1&1 != 0 && a > cLimit {
									if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord = (outWord << 8) | 0xff
										w1 <<= 8
										w2 <<= 8
										continue
									}
								}
							}
							for range 8 {
								context |= uint32(w1>>63) << 4
								cx := &ctxArr[context&0xffff]
								st := cx.state
								nextBase := (context<<1)&0xf7ee | uint32(w2>>63)<<11
								w1 <<= 1
								w2 <<= 1
								a -= uint32(arithStates[st])
								var bVal int
								if a <= cLimit {
									var shift uint32
									bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
									a <<= shift & 15
									if shift <= ct {
										c <<= shift & 15
										ct -= shift
									} else {
										c, ct = decoder.renormBytes(c, ct, shift)
									}
									cLimit = max(uint32(c>>32), defaultAShifted-1)
								} else {
									bVal = int(st & 1)
								}
								outWord = (outWord << 1) | uint64(bVal)
								context = nextBase | uint32(bVal)
							}
						}
						if outWord != 0 {
							binary.BigEndian.PutUint64(r0[idx:], outWord)
						}
						idx += 8
					}
				}
				if idx < end {
					b1 := r1[idx]
					b2 := r2[idx]
					for idx < end {
						nb1 := r1[idx+1]
						nb2 := r2[idx+1]
						window1 := (uint16(b1)<<8 | uint16(nb1)) << 3
						window2 := (uint16(b2)<<8 | uint16(nb2)) << 3
						b1 = nb1
						b2 = nb2
						if context == 0 && (window1|window2)&0xff00 == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
									a -= qe << 3
									idx++
									continue
								}
							}
						} else if context == 0xffef && (window1&window2&0xff00) == 0xff00 {
							if state1 := ctxArr[0xffff].state; state1&1 != 0 && a > cLimit {
								if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
									r0[idx] = 0xff
									a -= qe << 3
									idx++
									continue
								}
							}
						}
						var outByte byte
						for range 8 {
							context |= uint32(window1>>15) << 4
							cx := &ctxArr[context&0xffff]
							st := cx.state
							nextBase := (context<<1)&0xf7ee | uint32(window2>>15)<<11
							window1 <<= 1
							window2 <<= 1
							a -= uint32(arithStates[st])
							var bVal int
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
							outByte = (outByte << 1) | byte(bVal)
							context = nextBase | uint32(bVal)
						}
						if outByte != 0 {
							r0[idx] = outByte
						}
						idx++
					}
				}
				w = interiorBytes << 3
			}
		} else if interiorBytes > 0 {
			end := int(interiorBytes)
			r0 := row[:end]
			r1 := row1[:end+1]
			r2 := row2[:end+1]
			sk := skipRow[:end]
			_ = r0[end-1]
			_ = r1[end]
			_ = r2[end]
			_ = sk[end-1]
			for idx := 0; idx < end; idx++ {
				skipByte := sk[idx]
				if skipByte == 0xff {
					pair1 := uint32(r1[idx])<<8 | uint32(r1[idx+1])
					pair2 := uint32(r2[idx])<<8 | uint32(r2[idx+1])
					context = (pair1 & 0x07e0) | ((pair2 << 6) & 0xf800)
					continue
				}
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				window1 := (uint16(r1[idx])<<8 | uint16(r1[idx+1])) << 3
				window2 := (uint16(r2[idx])<<8 | uint16(r2[idx+1])) << 3
				var outByte byte
				if skipByte == 0 {
					if (context | uint32((window1|window2)&0xff00)) == 0 {
						if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
							if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								continue
							}
						}
					} else if context == 0xffef && (window1&window2&0xff00) == 0xff00 {
						if state1 := ctxArr[0xffff].state; state1&1 != 0 && a > cLimit {
							if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								r0[idx] = 0xff
								continue
							}
						}
					}
					for range 8 {
						context |= uint32(window1>>15) << 4
						cx := &ctxArr[context&0xffff]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0xf7ee | uint32(window2>>15)<<11 | uint32(bVal)
						window1 <<= 1
						window2 <<= 1
					}
				} else {
					for range 8 {
						context |= uint32(window1>>15) << 4
						bVal := 0
						if skipByte&0x80 == 0 {
							cx := &ctxArr[context&0xffff]
							st := cx.state
							a -= uint32(arithStates[st])
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0xf7ee | uint32(window2>>15)<<11 | uint32(bVal)
						window1 <<= 1
						window2 <<= 1
						skipByte <<= 1
					}
				}
				if outByte != 0 {
					r0[idx] = outByte
				}
			}
			w = interiorBytes << 3
		}
		for ; w < gbw; w++ {
			bVal := 0
			row1Next := getPixelFromRow(row1, w+3, img.width)
			row2Next := getPixelFromRow(row2, w+3, img.width)
			context |= row1Next << 4
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				cx := &ctxArr[context&0xffff]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0xf7ee | row2Next<<11 | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate0Opt3Narrow 使用单行uint64寄存器快路解码宽度不超过56像素的模板0
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate0Opt3Narrow(state *ProgressiveArithDecodeState) JBig2SegmentState {
	ctx := g.ctx
	if err := checkContext(ctx); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	img := *state.Image
	ctxArr := (*[65536]ArithCtx)(state.GbContexts)
	decoder := state.ArithDecoder
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	gbh := g.GBH
	stride := int(img.stride)
	dstBuf := img.data[:len(img.data)+imageTailPadding]
	widthMask := ^uint64(0) << uint(64-gbw)
	outShift := uint(64 - gbw)
	loopIndex := g.loopIndex
	ltp := g.ltp
	tpgdon := g.TPGDON
	var r1Bits, r2Bits uint64
	if loopIndex > 0 {
		h := int(loopIndex)
		r1Bits = binary.BigEndian.Uint64(dstBuf[(h-1)*stride:]) & widthMask
		if h >= 2 {
			r2Bits = binary.BigEndian.Uint64(dstBuf[(h-2)*stride:]) & widthMask
		}
	}
	dstCur := dstBuf[int(loopIndex)*stride:]
	for ; loopIndex < gbh; loopIndex, dstCur = loopIndex+1, dstCur[stride:] {
		if loopIndex&63 == 63 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.loopIndex = loopIndex
				g.ltp = ltp
				g.err = err
				return JBig2SegmentError
			}
		}
		if tpgdon {
			cx := &ctxArr[0x9b25]
			st := cx.state
			a -= uint32(arithStates[st])
			bit := int(st & 1)
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			}
			if bit != 0 {
				ltp ^= 1
			}
		}
		if ltp == 1 {
			if r1Bits != 0 {
				binary.BigEndian.PutUint64(dstCur, r1Bits)
			}
			r2Bits = r1Bits
			continue
		}
		if r1Bits == 0 && r2Bits == 0 {
			if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[state0]); uint64(gbw)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(gbw) * qe
					r2Bits = 0
					r1Bits = 0
					continue
				}
			}
		}
		context := uint32(r1Bits>>60)<<4 | uint32(r2Bits>>61)<<11
		w1 := r1Bits << 4
		w2 := r2Bits << 3
		outBits := uint64(1) << uint(63-gbw)
		for int64(outBits) >= 0 {
			cx := &ctxArr[context&0xffff]
			st := cx.state
			nextBase := (context<<1)&0xf7ee | uint32(w1>>63)<<4 | uint32(w2>>63)<<11
			w1 <<= 1
			w2 <<= 1
			a -= uint32(arithStates[st])
			bVal := int(st & 1)
			if a <= cLimit {
				var shift uint32
				bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			}
			outBits = (outBits << 1) | uint64(bVal)
			context = nextBase | uint32(bVal)
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstCur, outAligned)
		}
		r2Bits = r1Bits
		r1Bits = outAligned
	}
	g.loopIndex = loopIndex
	g.ltp = ltp
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate0Extended 模板0扩展自适应像素解码
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate0Extended(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	var atX, atY [12]int32
	for i := 0; i < 4; i++ {
		atX[i] = g.GBAT[2*i]
		atY[i] = g.GBAT[2*i+1]
	}
	for i := 0; i < 8; i++ {
		atX[4+i] = g.GBATEXT[2*i]
		atY[4+i] = g.GBATEXT[2*i+1]
	}
	shifts := [12]uint{1, 13, 9, 14, 12, 5, 2, 3, 11, 4, 15, 10}
	type extWinAT struct {
		idx   int
		dx    int32
		shift uint
	}
	type extSameAT struct {
		dist  uint
		shift uint
	}
	canWindow := true
	var winATs [12]extWinAT
	var sameATs [12]extSameAT
	winATCount := 0
	sameATCount := 0
	for i := 0; i < 12; i++ {
		if atY[i] > 0 || (atY[i] == 0 && atX[i] >= 0) {
			canWindow = false
			break
		}
		if atY[i] == 0 && atX[i] >= -7 {
			sameATs[sameATCount] = extSameAT{dist: uint(-atX[i] - 1), shift: shifts[i]}
			sameATCount++
		} else {
			winATs[winATCount] = extWinAT{idx: i, dx: atX[i], shift: shifts[i]}
			winATCount++
		}
	}
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	width := img.width
	stride := img.stride
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &gbContexts[0x9b25]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row := img.row(h)
		row1 := img.row(h - 1)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		var atRows [12][]byte
		for i := 0; i < 12; i++ {
			atRows[i] = img.row(h + atY[i])
		}
		baseCtx := getPixelFromRow(row1, 1, width)<<6 | getPixelFromRow(row1, 0, width)<<7
		var curHist uint16
		safeStart := int32(0)
		safeEnd := int32(0)
		var activeWinATs [12]extWinAT
		activeWinCount := 0
		if canWindow {
			safeEnd = gbw &^ 7
			if row1 != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, 2, width, stride)
			}
			for k := 0; k < winATCount; k++ {
				item := winATs[k]
				if atRows[item.idx] != nil {
					activeWinATs[activeWinCount] = item
					activeWinCount++
					safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, item.dx, width, stride)
				}
			}
			if skipRow != nil {
				safeEnd = min(safeEnd, skipWidth&^7)
			}
			if safeStart >= safeEnd {
				safeStart = gbw
				safeEnd = gbw
			}
		} else {
			safeStart = gbw
			safeEnd = gbw
		}
		w := int32(0)
		for ; w < safeStart; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx
				for i := 0; i < 12; i++ {
					context |= getPixelFromRow(atRows[i], w+atX[i], width) << shifts[i]
				}
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			curHist = (curHist << 1) | uint16(bVal)
			baseCtx = (baseCtx<<1)&0x0180 | getPixelFromRow(row1, w+2, width)<<6 | uint32(bVal)
		}
		var atWins [12]uint16
		for w < safeEnd {
			index := w >> 3
			var skipByte byte
			if skipRow != nil {
				skipByte = skipRow[index]
			}
			var win1 uint16
			if row1 != nil {
				win1 = loadRowWindow(row1, w+2)
			}
			if skipByte == 0xff {
				curHist <<= 8
				baseCtx = (uint32(win1>>8) & 0x07) << 6
				w += 8
				continue
			}
			if complete {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			for k := 0; k < activeWinCount; k++ {
				item := activeWinATs[k]
				atWins[k] = loadRowWindow(atRows[item.idx], w+item.dx)
			}
			var outByte byte
			if skipByte == 0 {
				for range 8 {
					context := baseCtx
					for k := 0; k < activeWinCount; k++ {
						context |= uint32(atWins[k]>>15) << activeWinATs[k].shift
						atWins[k] <<= 1
					}
					for k := 0; k < sameATCount; k++ {
						context |= uint32((curHist>>sameATs[k].dist)&1) << sameATs[k].shift
					}
					cx := &gbContexts[context]
					st := cx.state
					a -= uint32(arithStates[st])
					var bVal int
					if a <= cLimit {
						var shift uint32
						bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
						a <<= shift & 15
						if shift <= ct {
							c <<= shift & 15
							ct -= shift
						} else {
							c, ct = decoder.renormBytes(c, ct, shift)
						}
						cLimit = max(uint32(c>>32), defaultAShifted-1)
					} else {
						bVal = int(st & 1)
					}
					outByte = (outByte << 1) | byte(bVal)
					curHist = (curHist << 1) | uint16(bVal)
					baseCtx = (baseCtx<<1)&0x0180 | uint32(win1>>15)<<6 | uint32(bVal)
					win1 <<= 1
				}
			} else {
				for range 8 {
					bVal := 0
					if skipByte&0x80 == 0 {
						context := baseCtx
						for k := 0; k < activeWinCount; k++ {
							context |= uint32(atWins[k]>>15) << activeWinATs[k].shift
						}
						for k := 0; k < sameATCount; k++ {
							context |= uint32((curHist>>sameATs[k].dist)&1) << sameATs[k].shift
						}
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
					}
					for k := 0; k < activeWinCount; k++ {
						atWins[k] <<= 1
					}
					outByte = (outByte << 1) | byte(bVal)
					curHist = (curHist << 1) | uint16(bVal)
					baseCtx = (baseCtx<<1)&0x0180 | uint32(win1>>15)<<6 | uint32(bVal)
					win1 <<= 1
					skipByte <<= 1
				}
			}
			if outByte != 0 {
				row[index] = outByte
			}
			w += 8
		}
		for ; w < gbw; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx
				for i := 0; i < 12; i++ {
					context |= getPixelFromRow(atRows[i], w+atX[i], width) << shifts[i]
				}
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			baseCtx = (baseCtx<<1)&0x0180 | getPixelFromRow(row1, w+2, width)<<6 | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate0Unopt 按指定的自适应像素位置解码模板0
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate0Unopt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	ax0, ay0 := g.GBAT[0], g.GBAT[1]
	ax1, ay1 := g.GBAT[2], g.GBAT[3]
	ax2, ay2 := g.GBAT[4], g.GBAT[5]
	ax3, ay3 := g.GBAT[6], g.GBAT[7]
	canWindow := !(ay0 > 0 || (ay0 == 0 && ax0 >= 0) ||
		ay1 > 0 || (ay1 == 0 && ax1 >= 0) ||
		ay2 > 0 || (ay2 == 0 && ax2 >= 0) ||
		ay3 > 0 || (ay3 == 0 && ax3 >= 0))
	same0 := ay0 == 0 && ax0 >= -7 && ax0 <= -1
	same1 := ay1 == 0 && ax1 >= -7 && ax1 <= -1
	same2 := ay2 == 0 && ax2 >= -7 && ax2 <= -1
	same3 := ay3 == 0 && ax3 >= -7 && ax3 <= -1
	dist0 := uint(-ax0 - 1)
	dist1 := uint(-ax1 - 1)
	dist2 := uint(-ax2 - 1)
	dist3 := uint(-ax3 - 1)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	width := img.width
	stride := img.stride
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &gbContexts[0x9b25]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row := img.row(h)
		row1 := img.row(h - 1)
		row2 := img.row(h - 2)
		at0Row := img.row(h + ay0)
		at1Row := img.row(h + ay1)
		at2Row := img.row(h + ay2)
		at3Row := img.row(h + ay3)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		line1 := getPixelFromRow(row2, 1, width) | getPixelFromRow(row2, 0, width)<<1
		line2 := getPixelFromRow(row1, 2, width) | getPixelFromRow(row1, 1, width)<<1 | getPixelFromRow(row1, 0, width)<<2
		baseCtx := line1<<12 | line2<<5
		var curHist uint16
		safeStart := int32(0)
		safeEnd := int32(0)
		if canWindow {
			safeEnd = gbw &^ 7
			if row2 != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, 2, width, stride)
			}
			if row1 != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, 3, width, stride)
			}
			if !same0 && at0Row != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, ax0, width, stride)
			}
			if !same1 && at1Row != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, ax1, width, stride)
			}
			if !same2 && at2Row != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, ax2, width, stride)
			}
			if !same3 && at3Row != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, ax3, width, stride)
			}
			if skipRow != nil {
				safeEnd = min(safeEnd, skipWidth&^7)
			}
			if safeStart >= safeEnd {
				safeStart = gbw
				safeEnd = gbw
			}
		} else {
			safeStart = gbw
			safeEnd = gbw
		}
		w := int32(0)
		for ; w < safeStart; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx |
					getPixelFromRow(at0Row, w+ax0, width)<<4 |
					getPixelFromRow(at1Row, w+ax1, width)<<10 |
					getPixelFromRow(at2Row, w+ax2, width)<<11 |
					getPixelFromRow(at3Row, w+ax3, width)<<15
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			curHist = (curHist << 1) | uint16(bVal)
			baseCtx = (baseCtx<<1)&0x63ce | getPixelFromRow(row2, w+2, width)<<12 | getPixelFromRow(row1, w+3, width)<<5 | uint32(bVal)
		}
		for w < safeEnd {
			index := w >> 3
			var skipByte byte
			if skipRow != nil {
				skipByte = skipRow[index]
			}
			var win1, win2 uint16
			if row1 != nil {
				win1 = loadRowWindow(row1, w+3)
			}
			if row2 != nil {
				win2 = loadRowWindow(row2, w+2)
			}
			if skipByte == 0xff {
				curHist <<= 8
				baseCtx = (uint32(win2>>8)&0x07)<<12 | (uint32(win1>>8)&0x1f)<<5
				w += 8
				continue
			}
			if complete {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			var atW0, atW1, atW2, atW3 uint16
			if !same0 && at0Row != nil {
				atW0 = loadRowWindow(at0Row, w+ax0)
			}
			if !same1 && at1Row != nil {
				atW1 = loadRowWindow(at1Row, w+ax1)
			}
			if !same2 && at2Row != nil {
				atW2 = loadRowWindow(at2Row, w+ax2)
			}
			if !same3 && at3Row != nil {
				atW3 = loadRowWindow(at3Row, w+ax3)
			}
			var outByte byte
			if skipByte == 0 && !same1 && !same2 && !same3 {
				if same0 {
					for range 8 {
						context := baseCtx | uint32((curHist>>dist0)&1)<<4 |
							uint32(atW1>>15)<<10 | uint32(atW2>>15)<<11 | uint32(atW3>>15)<<15
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						curHist = (curHist << 1) | uint16(bVal)
						baseCtx = (baseCtx<<1)&0x63ce | uint32(win2>>15)<<12 | uint32(win1>>15)<<5 | uint32(bVal)
						win1 <<= 1
						win2 <<= 1
						atW1 <<= 1
						atW2 <<= 1
						atW3 <<= 1
					}
				} else {
					for range 8 {
						context := baseCtx | uint32(atW0>>15)<<4 |
							uint32(atW1>>15)<<10 | uint32(atW2>>15)<<11 | uint32(atW3>>15)<<15
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						curHist = (curHist << 1) | uint16(bVal)
						baseCtx = (baseCtx<<1)&0x63ce | uint32(win2>>15)<<12 | uint32(win1>>15)<<5 | uint32(bVal)
						win1 <<= 1
						win2 <<= 1
						atW0 <<= 1
						atW1 <<= 1
						atW2 <<= 1
						atW3 <<= 1
					}
				}
			} else {
				for range 8 {
					bVal := 0
					if skipByte&0x80 == 0 {
						var b0, b1, b2, b3 uint32
						if same0 {
							b0 = uint32((curHist >> dist0) & 1)
						} else {
							b0 = uint32(atW0 >> 15)
						}
						if same1 {
							b1 = uint32((curHist >> dist1) & 1)
						} else {
							b1 = uint32(atW1 >> 15)
						}
						if same2 {
							b2 = uint32((curHist >> dist2) & 1)
						} else {
							b2 = uint32(atW2 >> 15)
						}
						if same3 {
							b3 = uint32((curHist >> dist3) & 1)
						} else {
							b3 = uint32(atW3 >> 15)
						}
						context := baseCtx | b0<<4 | b1<<10 | b2<<11 | b3<<15
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
					}
					outByte = (outByte << 1) | byte(bVal)
					curHist = (curHist << 1) | uint16(bVal)
					baseCtx = (baseCtx<<1)&0x63ce | uint32(win2>>15)<<12 | uint32(win1>>15)<<5 | uint32(bVal)
					win1 <<= 1
					win2 <<= 1
					atW0 <<= 1
					atW1 <<= 1
					atW2 <<= 1
					atW3 <<= 1
					skipByte <<= 1
				}
			}
			if outByte != 0 {
				row[index] = outByte
			}
			w += 8
		}
		for ; w < gbw; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx |
					getPixelFromRow(at0Row, w+ax0, width)<<4 |
					getPixelFromRow(at1Row, w+ax1, width)<<10 |
					getPixelFromRow(at2Row, w+ax2, width)<<11 |
					getPixelFromRow(at3Row, w+ax3, width)<<15
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			baseCtx = (baseCtx<<1)&0x63ce | getPixelFromRow(row2, w+2, width)<<12 | getPixelFromRow(row1, w+3, width)<<5 | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate1Opt3 使用固定自适应像素位置解码模板1
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate1Opt3(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	if len(gbContexts) < 8192 {
		return JBig2SegmentError
	}
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	gbw := int32(g.GBW)
	if !hasSkip && gbw > 0 && gbw <= 56 && gbw == img.width && g.GBH <= uint32(img.height) &&
		cap(img.data) >= len(img.data)+imageTailPadding {
		return g.decodeTemplate1Opt3Narrow(state)
	}
	ctxArr := (*[8192]ArithCtx)(gbContexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &ctxArr[0x0795]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row2 := img.row(h - 2)
		row1 := img.row(h - 1)
		row := img.row(h)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		line1 := getPixelFromRow(row2, 2, img.width)
		line1 |= getPixelFromRow(row2, 1, img.width) << 1
		line1 |= getPixelFromRow(row2, 0, img.width) << 2
		line2 := getPixelFromRow(row1, 2, img.width)
		line2 |= getPixelFromRow(row1, 1, img.width) << 1
		line2 |= getPixelFromRow(row1, 0, img.width) << 2
		context := line2<<4 | line1<<9
		interiorEnd := min(gbw, img.width-3) &^ 7
		if row1 == nil || row2 == nil {
			interiorEnd = 0
		} else if skipRow != nil {
			interiorEnd = min(interiorEnd, skipWidth&^7)
		}
		interiorBytes := interiorEnd >> 3
		w := int32(0)
		if skipRow == nil {
			if complete && interiorBytes > 0 {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			if interiorBytes > 0 {
				end := int(interiorBytes)
				r0 := row[:end]
				r1 := row1[:end+1]
				r2 := row2[:end+1]
				_ = r0[end-1]
				_ = r1[end]
				_ = r2[end]
				idx := 0
				if end >= 8 {
					cur1 := binary.BigEndian.Uint64(r1)
					cur2 := binary.BigEndian.Uint64(r2)
					for idx+8 <= end {
						var nextW1, nextW2, w1, w2 uint64
						if idx+16 <= end {
							nextW1 = binary.BigEndian.Uint64(r1[idx+8:])
							nextW2 = binary.BigEndian.Uint64(r2[idx+8:])
							w1 = (cur1 << 3) | (nextW1 >> 61)
							w2 = (cur2 << 3) | (nextW2 >> 61)
						} else {
							w1 = (cur1 << 3) | uint64(r1[idx+8]>>5)
							w2 = (cur2 << 3) | uint64(r2[idx+8]>>5)
						}
						cur1 = nextW1
						cur2 = nextW2
						if context == 0 && (w1|w2) == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state0>>1]))>>31) >> 6; maxWords > 0 {
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										nn2 := binary.BigEndian.Uint64(r2[idx+8:])
										if ((cur1|cur2)<<3)|((nn1|nn2)>>61) != 0 {
											break
										}
										cur1 = nn1
										cur2 = nn2
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if ((cur1|cur2)<<3)|uint64((r1[idx+8]|r2[idx+8])>>5) == 0 {
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state0])
									continue
								}
							}
						} else if context == 0x1ff7 && (w1&w2) == ^uint64(0) {
							if state1 := ctxArr[0x1fff].state; state1&1 != 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state1>>1]))>>31) >> 6; maxWords > 0 {
									binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										nn2 := binary.BigEndian.Uint64(r2[idx+8:])
										if ((cur1&cur2)<<3)|((nn1&nn2)>>61) != ^uint64(0) {
											break
										}
										binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
										cur1 = nn1
										cur2 = nn2
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if ((cur1&cur2)<<3)|uint64((r1[idx+8]&r2[idx+8])>>5) == ^uint64(0) {
											binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state1])
									continue
								}
							}
						}
						var outWord uint64
						for range 8 {
							if context == 0 && (w1|w2)>>56 == 0 {
								if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
									if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord <<= 8
										w1 <<= 8
										w2 <<= 8
										continue
									}
								}
							} else if context == 0x1ff7 && (w1&w2)>>56 == 0xff {
								if state1 := ctxArr[0x1fff].state; state1&1 != 0 && a > cLimit {
									if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord = (outWord << 8) | 0xff
										w1 <<= 8
										w2 <<= 8
										continue
									}
								}
							}
							for range 8 {
								context |= uint32(w1>>63) << 3
								cx := &ctxArr[context&0x1fff]
								st := cx.state
								nextBase := (context<<1)&0x1df6 | uint32(w2>>63)<<9
								w1 <<= 1
								w2 <<= 1
								a -= uint32(arithStates[st])
								var bVal int
								if a <= cLimit {
									var shift uint32
									bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
									a <<= shift & 15
									if shift <= ct {
										c <<= shift & 15
										ct -= shift
									} else {
										c, ct = decoder.renormBytes(c, ct, shift)
									}
									cLimit = max(uint32(c>>32), defaultAShifted-1)
								} else {
									bVal = int(st & 1)
								}
								outWord = (outWord << 1) | uint64(bVal)
								context = nextBase | uint32(bVal)
							}
						}
						if outWord != 0 {
							binary.BigEndian.PutUint64(r0[idx:], outWord)
						}
						idx += 8
					}
				}
				if idx < end {
					b1 := r1[idx]
					b2 := r2[idx]
					for idx < end {
						nb1 := r1[idx+1]
						nb2 := r2[idx+1]
						window1 := (uint16(b1)<<8 | uint16(nb1)) << 3
						window2 := (uint16(b2)<<8 | uint16(nb2)) << 3
						b1 = nb1
						b2 = nb2
						if context == 0 && (window1|window2)&0xff00 == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
									a -= qe << 3
									idx++
									continue
								}
							}
						} else if context == 0x1ff7 && (window1&window2&0xff00) == 0xff00 {
							if state1 := ctxArr[0x1fff].state; state1&1 != 0 && a > cLimit {
								if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
									r0[idx] = 0xff
									a -= qe << 3
									idx++
									continue
								}
							}
						}
						var outByte byte
						for range 8 {
							context |= uint32(window1>>15) << 3
							cx := &ctxArr[context&0x1fff]
							st := cx.state
							nextBase := (context<<1)&0x1df6 | uint32(window2>>15)<<9
							window1 <<= 1
							window2 <<= 1
							a -= uint32(arithStates[st])
							var bVal int
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
							outByte = (outByte << 1) | byte(bVal)
							context = nextBase | uint32(bVal)
						}
						if outByte != 0 {
							r0[idx] = outByte
						}
						idx++
					}
				}
				w = interiorBytes << 3
			}
		} else if interiorBytes > 0 {
			end := int(interiorBytes)
			r0 := row[:end]
			r1 := row1[:end+1]
			r2 := row2[:end+1]
			sk := skipRow[:end]
			_ = r0[end-1]
			_ = r1[end]
			_ = r2[end]
			_ = sk[end-1]
			for idx := 0; idx < end; idx++ {
				skipByte := sk[idx]
				if skipByte == 0xff {
					pair1 := uint32(r1[idx])<<8 | uint32(r1[idx+1])
					pair2 := uint32(r2[idx])<<8 | uint32(r2[idx+1])
					context = ((pair1 >> 1) & 0x01f0) | ((pair2 << 4) & 0x1e00)
					continue
				}
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				window1 := (uint16(r1[idx])<<8 | uint16(r1[idx+1])) << 3
				window2 := (uint16(r2[idx])<<8 | uint16(r2[idx+1])) << 3
				var outByte byte
				if skipByte == 0 {
					if (context | uint32((window1|window2)&0xff00)) == 0 {
						if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
							if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								continue
							}
						}
					} else if context == 0x1ff7 && (window1&window2&0xff00) == 0xff00 {
						if state1 := ctxArr[0x1fff].state; state1&1 != 0 && a > cLimit {
							if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								r0[idx] = 0xff
								continue
							}
						}
					}
					for range 8 {
						context |= uint32(window1>>15) << 3
						cx := &ctxArr[context&0x1fff]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0x1df6 | uint32(window2>>15)<<9 | uint32(bVal)
						window1 <<= 1
						window2 <<= 1
					}
				} else {
					for range 8 {
						context |= uint32(window1>>15) << 3
						bVal := 0
						if skipByte&0x80 == 0 {
							cx := &ctxArr[context&0x1fff]
							st := cx.state
							a -= uint32(arithStates[st])
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0x1df6 | uint32(window2>>15)<<9 | uint32(bVal)
						window1 <<= 1
						window2 <<= 1
						skipByte <<= 1
					}
				}
				if outByte != 0 {
					r0[idx] = outByte
				}
			}
			w = interiorBytes << 3
		}
		for ; w < gbw; w++ {
			bVal := 0
			context |= getPixelFromRow(row1, w+3, img.width) << 3
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				cx := &ctxArr[context&0x1fff]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0x1df6 | getPixelFromRow(row2, w+3, img.width)<<9 | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate1Opt3Narrow 使用单行uint64寄存器快路解码宽度不超过56像素的模板1
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate1Opt3Narrow(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	ctxArr := (*[8192]ArithCtx)(state.GbContexts)
	decoder := state.ArithDecoder
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	gbh := g.GBH
	stride := int(img.stride)
	dstBuf := img.data[:len(img.data)+imageTailPadding]
	widthMask := ^uint64(0) << uint(64-gbw)
	outShift := uint(64 - gbw)
	loopIndex := g.loopIndex
	ltp := g.ltp
	tpgdon := g.TPGDON
	ctx := g.ctx
	var r1Bits, r2Bits uint64
	if loopIndex > 0 {
		h := int(loopIndex)
		r1Bits = binary.BigEndian.Uint64(dstBuf[(h-1)*stride:]) & widthMask
		if h >= 2 {
			r2Bits = binary.BigEndian.Uint64(dstBuf[(h-2)*stride:]) & widthMask
		}
	}
	rowOff := int(loopIndex) * stride
	for ; loopIndex < gbh; loopIndex, rowOff = loopIndex+1, rowOff+stride {
		if loopIndex&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.loopIndex = loopIndex
				g.ltp = ltp
				g.err = err
				return JBig2SegmentError
			}
		}
		if tpgdon {
			cx := &ctxArr[0x0795]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				ltp ^= 1
			}
		}
		if ltp == 1 {
			if r1Bits != 0 {
				binary.BigEndian.PutUint64(dstBuf[rowOff:], r1Bits)
			}
			r2Bits = r1Bits
			continue
		}
		if r1Bits == 0 && r2Bits == 0 {
			if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[state0]); uint64(gbw)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(gbw) * qe
					r2Bits = 0
					r1Bits = 0
					continue
				}
			}
		}
		context := uint32(r1Bits>>60)<<3 | uint32(r2Bits>>61)<<9
		w1 := r1Bits << 4
		w2 := r2Bits << 3
		outBits := uint64(1) << uint(63-gbw)
		for int64(outBits) >= 0 {
			idx := context & 0x1fff
			cx := &ctxArr[idx]
			st := cx.state
			nextBase := (idx<<1)&0x1df6 | uint32(w1>>63)<<3 | uint32(w2>>63)<<9
			w1 <<= 1
			w2 <<= 1
			a -= uint32(arithStates[st])
			var bVal int
			if a <= cLimit {
				var shift uint32
				bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bVal = int(st & 1)
			}
			outBits = (outBits << 1) | uint64(bVal)
			context = nextBase | uint32(bVal)
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		}
		r2Bits = r1Bits
		r1Bits = outAligned
	}
	g.loopIndex = loopIndex
	g.ltp = ltp
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate1Unopt 按指定的自适应像素位置解码模板1
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate1Unopt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	return g.decodeTemplateUnopt(state, 1)
}

// decodeTemplate2Opt 通过字节滑窗和滚动上下文解码固定位置的模板2
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate2Opt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	if len(gbContexts) < 1024 {
		return JBig2SegmentError
	}
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	gbw := int32(g.GBW)
	if !hasSkip && gbw > 0 && gbw <= 56 && gbw == img.width && g.GBH <= uint32(img.height) &&
		cap(img.data) >= len(img.data)+imageTailPadding {
		return g.decodeTemplate2OptNarrow(state)
	}
	ctxArr := (*[1024]ArithCtx)(gbContexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &ctxArr[0x00e5]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row2 := img.row(h - 2)
		row1 := img.row(h - 1)
		row := img.row(h)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		line1 := getPixelFromRow(row2, 1, img.width)
		line1 |= getPixelFromRow(row2, 0, img.width) << 1
		line2 := getPixelFromRow(row1, 1, img.width)
		line2 |= getPixelFromRow(row1, 0, img.width) << 1
		context := line2<<3 | line1<<7
		interiorEnd := min(gbw, img.width-2) &^ 7
		if row1 == nil || row2 == nil {
			interiorEnd = 0
		} else if skipRow != nil {
			interiorEnd = min(interiorEnd, skipWidth&^7)
		}
		interiorBytes := interiorEnd >> 3
		w := int32(0)
		if skipRow == nil {
			if complete && interiorBytes > 0 {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			if interiorBytes > 0 {
				end := int(interiorBytes)
				r0 := row[:end]
				r1 := row1[:end+1]
				r2 := row2[:end+1]
				_ = r0[end-1]
				_ = r1[end]
				_ = r2[end]
				idx := 0
				if end >= 8 {
					cur1 := binary.BigEndian.Uint64(r1)
					cur2 := binary.BigEndian.Uint64(r2)
					for idx+8 <= end {
						var nextW1, nextW2, w1, w2 uint64
						if idx+16 <= end {
							nextW1 = binary.BigEndian.Uint64(r1[idx+8:])
							nextW2 = binary.BigEndian.Uint64(r2[idx+8:])
							w1 = (cur1 << 2) | (nextW1 >> 62)
							w2 = (cur2 << 2) | (nextW2 >> 62)
						} else {
							w1 = (cur1 << 2) | uint64(r1[idx+8]>>6)
							w2 = (cur2 << 2) | uint64(r2[idx+8]>>6)
						}
						cur1 = nextW1
						cur2 = nextW2
						if context == 0 && (w1|w2) == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state0>>1]))>>31) >> 6; maxWords > 0 {
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										nn2 := binary.BigEndian.Uint64(r2[idx+8:])
										if ((cur1|cur2)<<2)|((nn1|nn2)>>62) != 0 {
											break
										}
										cur1 = nn1
										cur2 = nn2
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if ((cur1|cur2)<<2)|uint64((r1[idx+8]|r2[idx+8])>>6) == 0 {
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state0])
									continue
								}
							}
						} else if context == 0x03fb && (w1&w2) == ^uint64(0) {
							if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state1>>1]))>>31) >> 6; maxWords > 0 {
									binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										nn2 := binary.BigEndian.Uint64(r2[idx+8:])
										if ((cur1&cur2)<<2)|((nn1&nn2)>>62) != ^uint64(0) {
											break
										}
										binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
										cur1 = nn1
										cur2 = nn2
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if ((cur1&cur2)<<2)|uint64((r1[idx+8]&r2[idx+8])>>6) == ^uint64(0) {
											binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state1])
									continue
								}
							}
						}
						var outWord uint64
						for range 8 {
							if context == 0 && (w1|w2)>>56 == 0 {
								if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
									if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord <<= 8
										w1 <<= 8
										w2 <<= 8
										continue
									}
								}
							} else if context == 0x03fb && (w1&w2)>>56 == 0xff {
								if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
									if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord = (outWord << 8) | 0xff
										w1 <<= 8
										w2 <<= 8
										continue
									}
								}
							}
							for range 8 {
								context |= uint32(w1>>63) << 2
								cx := &ctxArr[context&0x03ff]
								st := cx.state
								nextBase := (context<<1)&0x037a | uint32(w2>>63)<<7
								w1 <<= 1
								w2 <<= 1
								a -= uint32(arithStates[st])
								var bVal int
								if a <= cLimit {
									var shift uint32
									bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
									a <<= shift & 15
									if shift <= ct {
										c <<= shift & 15
										ct -= shift
									} else {
										c, ct = decoder.renormBytes(c, ct, shift)
									}
									cLimit = max(uint32(c>>32), defaultAShifted-1)
								} else {
									bVal = int(st & 1)
								}
								outWord = (outWord << 1) | uint64(bVal)
								context = nextBase | uint32(bVal)
							}
						}
						if outWord != 0 {
							binary.BigEndian.PutUint64(r0[idx:], outWord)
						}
						idx += 8
					}
				}
				if idx < end {
					b1 := r1[idx]
					b2 := r2[idx]
					for idx < end {
						nb1 := r1[idx+1]
						nb2 := r2[idx+1]
						window1 := (uint16(b1)<<8 | uint16(nb1)) << 2
						window2 := (uint16(b2)<<8 | uint16(nb2)) << 2
						b1 = nb1
						b2 = nb2
						if context == 0 && (window1|window2)&0xff00 == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
									a -= qe << 3
									idx++
									continue
								}
							}
						} else if context == 0x03fb && (window1&window2&0xff00) == 0xff00 {
							if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
								if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
									r0[idx] = 0xff
									a -= qe << 3
									idx++
									continue
								}
							}
						}
						var outByte byte
						for range 8 {
							context |= uint32(window1>>15) << 2
							cx := &ctxArr[context&0x03ff]
							st := cx.state
							nextBase := (context<<1)&0x037a | uint32(window2>>15)<<7
							window1 <<= 1
							window2 <<= 1
							a -= uint32(arithStates[st])
							var bVal int
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
							outByte = (outByte << 1) | byte(bVal)
							context = nextBase | uint32(bVal)
						}
						if outByte != 0 {
							r0[idx] = outByte
						}
						idx++
					}
				}
				w = interiorBytes << 3
			}
		} else if interiorBytes > 0 {
			end := int(interiorBytes)
			r0 := row[:end]
			r1 := row1[:end+1]
			r2 := row2[:end+1]
			sk := skipRow[:end]
			_ = r0[end-1]
			_ = r1[end]
			_ = r2[end]
			_ = sk[end-1]
			for idx := 0; idx < end; idx++ {
				skipByte := sk[idx]
				if skipByte == 0xff {
					pair1 := uint32(r1[idx])<<8 | uint32(r1[idx+1])
					pair2 := uint32(r2[idx])<<8 | uint32(r2[idx+1])
					context = ((pair1 >> 3) & 0x0078) | ((pair2 << 1) & 0x0380)
					continue
				}
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				window1 := (uint16(r1[idx])<<8 | uint16(r1[idx+1])) << 2
				window2 := (uint16(r2[idx])<<8 | uint16(r2[idx+1])) << 2
				var outByte byte
				if skipByte == 0 {
					if (context | uint32((window1|window2)&0xff00)) == 0 {
						if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
							if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								continue
							}
						}
					} else if context == 0x03fb && (window1&window2&0xff00) == 0xff00 {
						if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
							if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								r0[idx] = 0xff
								continue
							}
						}
					}
					for range 8 {
						context |= uint32(window1>>15) << 2
						cx := &ctxArr[context&0x03ff]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0x037a | uint32(window2>>15)<<7 | uint32(bVal)
						window1 <<= 1
						window2 <<= 1
					}
				} else {
					for range 8 {
						context |= uint32(window1>>15) << 2
						bVal := 0
						if skipByte&0x80 == 0 {
							cx := &ctxArr[context&0x03ff]
							st := cx.state
							a -= uint32(arithStates[st])
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0x037a | uint32(window2>>15)<<7 | uint32(bVal)
						window1 <<= 1
						window2 <<= 1
						skipByte <<= 1
					}
				}
				if outByte != 0 {
					r0[idx] = outByte
				}
			}
			w = interiorBytes << 3
		}
		for ; w < gbw; w++ {
			bVal := 0
			context |= getPixelFromRow(row1, w+2, img.width) << 2
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				cx := &ctxArr[context&0x03ff]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0x037a | getPixelFromRow(row2, w+2, img.width)<<7 | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate2OptNarrow 使用单行uint64寄存器快路解码宽度不超过56像素的模板2
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate2OptNarrow(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	ctxArr := (*[1024]ArithCtx)(state.GbContexts)
	decoder := state.ArithDecoder
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	gbh := g.GBH
	stride := int(img.stride)
	dstBuf := img.data[:len(img.data)+imageTailPadding]
	widthMask := ^uint64(0) << uint(64-gbw)
	outShift := uint(64 - gbw)
	loopIndex := g.loopIndex
	ltp := g.ltp
	tpgdon := g.TPGDON
	ctx := g.ctx
	var r1Bits, r2Bits uint64
	if loopIndex > 0 {
		h := int(loopIndex)
		r1Bits = binary.BigEndian.Uint64(dstBuf[(h-1)*stride:]) & widthMask
		if h >= 2 {
			r2Bits = binary.BigEndian.Uint64(dstBuf[(h-2)*stride:]) & widthMask
		}
	}
	rowOff := int(loopIndex) * stride
	for ; loopIndex < gbh; loopIndex, rowOff = loopIndex+1, rowOff+stride {
		if loopIndex&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.loopIndex = loopIndex
				g.ltp = ltp
				g.err = err
				return JBig2SegmentError
			}
		}
		if tpgdon {
			cx := &ctxArr[0x00e5]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				ltp ^= 1
			}
		}
		if ltp == 1 {
			if r1Bits != 0 {
				binary.BigEndian.PutUint64(dstBuf[rowOff:], r1Bits)
			}
			r2Bits = r1Bits
			continue
		}
		if r1Bits == 0 && r2Bits == 0 {
			if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[state0]); uint64(gbw)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(gbw) * qe
					r2Bits = 0
					r1Bits = 0
					continue
				}
			}
		}
		context := uint32(r1Bits>>61)<<2 | uint32(r2Bits>>62)<<7
		w1 := r1Bits << 3
		w2 := r2Bits << 2
		outBits := uint64(1) << uint(63-gbw)
		for int64(outBits) >= 0 {
			idx := context & 0x03ff
			cx := &ctxArr[idx]
			st := cx.state
			nextBase := (idx<<1)&0x037a | uint32(w1>>63)<<2 | uint32(w2>>63)<<7
			w1 <<= 1
			w2 <<= 1
			a -= uint32(arithStates[st])
			var bVal int
			if a <= cLimit {
				var shift uint32
				bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bVal = int(st & 1)
			}
			outBits = (outBits << 1) | uint64(bVal)
			context = nextBase | uint32(bVal)
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		}
		r2Bits = r1Bits
		r1Bits = outAligned
	}
	g.loopIndex = loopIndex
	g.ltp = ltp
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate3Opt 通过字节滑窗和滚动上下文解码固定位置的模板3
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate3Opt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	if len(gbContexts) < 1024 {
		return JBig2SegmentError
	}
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	gbw := int32(g.GBW)
	if !hasSkip && gbw > 0 && gbw <= 56 && gbw == img.width && g.GBH <= uint32(img.height) &&
		cap(img.data) >= len(img.data)+imageTailPadding {
		return g.decodeTemplate3OptNarrow(state)
	}
	ctxArr := (*[1024]ArithCtx)(gbContexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &ctxArr[0x0195]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		previousRow := img.row(h - 1)
		row := img.row(h)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		context := getPixelFromRow(previousRow, 1, img.width) << 5
		context |= getPixelFromRow(previousRow, 0, img.width) << 6
		interiorEnd := min(gbw, img.width-2) &^ 7
		if previousRow == nil {
			interiorEnd = 0
		} else if skipRow != nil {
			interiorEnd = min(interiorEnd, skipWidth&^7)
		}
		interiorBytes := interiorEnd >> 3
		w := int32(0)
		if skipRow == nil {
			if complete && interiorBytes > 0 {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			if interiorBytes > 0 {
				end := int(interiorBytes)
				r0 := row[:end]
				r1 := previousRow[:end+1]
				_ = r0[end-1]
				_ = r1[end]
				idx := 0
				if end >= 8 {
					cur1 := binary.BigEndian.Uint64(r1)
					for idx+8 <= end {
						var nextW1, w1 uint64
						if idx+16 <= end {
							nextW1 = binary.BigEndian.Uint64(r1[idx+8:])
							w1 = (cur1 << 2) | (nextW1 >> 62)
						} else {
							w1 = (cur1 << 2) | uint64(r1[idx+8]>>6)
						}
						cur1 = nextW1
						if context == 0 && w1 == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state0>>1]))>>31) >> 6; maxWords > 0 {
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										if (cur1<<2)|(nn1>>62) != 0 {
											break
										}
										cur1 = nn1
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if (cur1<<2)|uint64(r1[idx+8]>>6) == 0 {
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state0])
									continue
								}
							}
						} else if context == 0x03ef && w1 == ^uint64(0) {
							if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
								if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[state1>>1]))>>31) >> 6; maxWords > 0 {
									binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
									skipped := uint32(1)
									idx += 8
									for skipped < maxWords && idx+16 <= end {
										nn1 := binary.BigEndian.Uint64(r1[idx+8:])
										if (cur1<<2)|(nn1>>62) != ^uint64(0) {
											break
										}
										binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
										cur1 = nn1
										idx += 8
										skipped++
									}
									if skipped < maxWords && idx+8 <= end && idx+16 > end {
										if (cur1<<2)|uint64(r1[idx+8]>>6) == ^uint64(0) {
											binary.LittleEndian.PutUint64(r0[idx:], ^uint64(0))
											idx += 8
											skipped++
										}
									}
									a -= (skipped << 6) * uint32(arithStates[state1])
									continue
								}
							}
						}
						var outWord uint64
						for range 8 {
							if context == 0 && w1>>56 == 0 {
								if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
									if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord <<= 8
										w1 <<= 8
										continue
									}
								}
							} else if context == 0x03ef && w1>>56 == 0xff {
								if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
									if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
										a -= qe << 3
										outWord = (outWord << 8) | 0xff
										w1 <<= 8
										continue
									}
								}
							}
							for range 8 {
								context |= uint32(w1>>63) << 4
								cx := &ctxArr[context&0x03ff]
								st := cx.state
								nextBase := (context << 1) & 0x03ee
								w1 <<= 1
								a -= uint32(arithStates[st])
								var bVal int
								if a <= cLimit {
									var shift uint32
									bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
									a <<= shift & 15
									if shift <= ct {
										c <<= shift & 15
										ct -= shift
									} else {
										c, ct = decoder.renormBytes(c, ct, shift)
									}
									cLimit = max(uint32(c>>32), defaultAShifted-1)
								} else {
									bVal = int(st & 1)
								}
								outWord = (outWord << 1) | uint64(bVal)
								context = nextBase | uint32(bVal)
							}
						}
						if outWord != 0 {
							binary.BigEndian.PutUint64(r0[idx:], outWord)
						}
						idx += 8
					}
				}
				if idx < end {
					b1 := r1[idx]
					for idx < end {
						nb1 := r1[idx+1]
						window1 := (uint16(b1)<<8 | uint16(nb1)) << 2
						b1 = nb1
						if context == 0 && window1&0xff00 == 0 {
							if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
								if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
									a -= qe << 3
									idx++
									continue
								}
							}
						} else if context == 0x03ef && (window1&0xff00) == 0xff00 {
							if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
								if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
									r0[idx] = 0xff
									a -= qe << 3
									idx++
									continue
								}
							}
						}
						var outByte byte
						for range 8 {
							context |= uint32(window1>>15) << 4
							cx := &ctxArr[context&0x03ff]
							st := cx.state
							nextBase := (context << 1) & 0x03ee
							window1 <<= 1
							a -= uint32(arithStates[st])
							var bVal int
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
							outByte = (outByte << 1) | byte(bVal)
							context = nextBase | uint32(bVal)
						}
						if outByte != 0 {
							r0[idx] = outByte
						}
						idx++
					}
				}
				w = interiorBytes << 3
			}
		} else if interiorBytes > 0 {
			end := int(interiorBytes)
			r0 := row[:end]
			r1 := previousRow[:end+1]
			sk := skipRow[:end]
			_ = r0[end-1]
			_ = r1[end]
			_ = sk[end-1]
			for idx := 0; idx < end; idx++ {
				skipByte := sk[idx]
				if skipByte == 0xff {
					pair1 := uint32(r1[idx])<<8 | uint32(r1[idx+1])
					context = (pair1 >> 1) & 0x03e0
					continue
				}
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				window1 := (uint16(r1[idx])<<8 | uint16(r1[idx+1])) << 2
				var outByte byte
				if skipByte == 0 {
					if (context | uint32(window1&0xff00)) == 0 {
						if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
							if qe := uint32(arithStates[state0]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								continue
							}
						}
					} else if context == 0x03ef && (window1&0xff00) == 0xff00 {
						if state1 := ctxArr[0x03ff].state; state1&1 != 0 && a > cLimit {
							if qe := uint32(arithStates[state1]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								r0[idx] = 0xff
								continue
							}
						}
					}
					for range 8 {
						context |= uint32(window1>>15) << 4
						cx := &ctxArr[context&0x03ff]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0x03ee | uint32(bVal)
						window1 <<= 1
					}
				} else {
					for range 8 {
						context |= uint32(window1>>15) << 4
						bVal := 0
						if skipByte&0x80 == 0 {
							cx := &ctxArr[context&0x03ff]
							st := cx.state
							a -= uint32(arithStates[st])
							if a <= cLimit {
								var shift uint32
								bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
								a <<= shift & 15
								if shift <= ct {
									c <<= shift & 15
									ct -= shift
								} else {
									c, ct = decoder.renormBytes(c, ct, shift)
								}
								cLimit = max(uint32(c>>32), defaultAShifted-1)
							} else {
								bVal = int(st & 1)
							}
						}
						outByte = (outByte << 1) | byte(bVal)
						context = (context<<1)&0x03ee | uint32(bVal)
						window1 <<= 1
						skipByte <<= 1
					}
				}
				if outByte != 0 {
					r0[idx] = outByte
				}
			}
			w = interiorBytes << 3
		}
		for ; w < gbw; w++ {
			bVal := 0
			context |= getPixelFromRow(previousRow, w+2, img.width) << 4
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				cx := &ctxArr[context&0x03ff]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0x03ee | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate3OptNarrow 使用单行uint64寄存器快路解码宽度不超过56像素的模板3
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate3OptNarrow(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	ctxArr := (*[1024]ArithCtx)(state.GbContexts)
	decoder := state.ArithDecoder
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	gbh := g.GBH
	stride := int(img.stride)
	dstBuf := img.data[:len(img.data)+imageTailPadding]
	widthMask := ^uint64(0) << uint(64-gbw)
	outShift := uint(64 - gbw)
	loopIndex := g.loopIndex
	ltp := g.ltp
	tpgdon := g.TPGDON
	ctx := g.ctx
	var r1Bits uint64
	if loopIndex > 0 {
		h := int(loopIndex)
		r1Bits = binary.BigEndian.Uint64(dstBuf[(h-1)*stride:]) & widthMask
	}
	rowOff := int(loopIndex) * stride
	for ; loopIndex < gbh; loopIndex, rowOff = loopIndex+1, rowOff+stride {
		if loopIndex&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.loopIndex = loopIndex
				g.ltp = ltp
				g.err = err
				return JBig2SegmentError
			}
		}
		if tpgdon {
			cx := &ctxArr[0x0195]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				ltp ^= 1
			}
		}
		if ltp == 1 {
			if r1Bits != 0 {
				binary.BigEndian.PutUint64(dstBuf[rowOff:], r1Bits)
			}
			continue
		}
		if r1Bits == 0 {
			if state0 := ctxArr[0].state; state0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[state0]); uint64(gbw)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(gbw) * qe
					r1Bits = 0
					continue
				}
			}
		}
		context := uint32(r1Bits>>61) << 4
		w1 := r1Bits << 3
		outBits := uint64(1) << uint(63-gbw)
		for int64(outBits) >= 0 {
			idx := context & 0x03ff
			cx := &ctxArr[idx]
			st := cx.state
			nextBase := (idx<<1)&0x03ee | uint32(w1>>63)<<4
			w1 <<= 1
			a -= uint32(arithStates[st])
			var bVal int
			if a <= cLimit {
				var shift uint32
				bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bVal = int(st & 1)
			}
			outBits = (outBits << 1) | uint64(bVal)
			context = nextBase | uint32(bVal)
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		}
		r1Bits = outAligned
	}
	g.loopIndex = loopIndex
	g.ltp = ltp
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplateUnopt 按模板及自适应像素位置解码模板0至2
// 入参: state 解码状态, opt 模板编号
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplateUnopt(state *ProgressiveArithDecodeState, opt int) JBig2SegmentState {
	if opt == 0 {
		return g.decodeTemplate0Unopt(state)
	}
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	ax0, ay0 := g.GBAT[0], g.GBAT[1]
	canWindow := !(ay0 > 0 || (ay0 == 0 && ax0 >= 0))
	same0 := ay0 == 0 && ax0 >= -7 && ax0 <= -1
	dist0 := uint(-ax0 - 1)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	width := img.width
	stride := img.stride
	var tpgdCtx uint32
	var atShift, r1Shift, r2Shift uint
	var ctxMask uint32
	var rowNextDx int32
	if opt == 1 {
		tpgdCtx = 0x0795
		atShift = 3
		r1Shift = 4
		r2Shift = 9
		ctxMask = 0x1de6
		rowNextDx = 3
	} else {
		tpgdCtx = 0x00e5
		atShift = 2
		r1Shift = 3
		r2Shift = 7
		ctxMask = 0x0372
		rowNextDx = 2
	}
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &gbContexts[tpgdCtx]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row := img.row(h)
		row1 := img.row(h - 1)
		row2 := img.row(h - 2)
		at0Row := img.row(h + ay0)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		var baseCtx uint32
		if opt == 1 {
			line1 := getPixelFromRow(row2, 2, width) | getPixelFromRow(row2, 1, width)<<1 | getPixelFromRow(row2, 0, width)<<2
			line2 := getPixelFromRow(row1, 2, width) | getPixelFromRow(row1, 1, width)<<1 | getPixelFromRow(row1, 0, width)<<2
			baseCtx = line1<<9 | line2<<4
		} else {
			line1 := getPixelFromRow(row2, 1, width) | getPixelFromRow(row2, 0, width)<<1
			line2 := getPixelFromRow(row1, 1, width) | getPixelFromRow(row1, 0, width)<<1
			baseCtx = line1<<7 | line2<<3
		}
		var curHist uint16
		safeStart := int32(0)
		safeEnd := int32(0)
		if canWindow {
			safeEnd = gbw &^ 7
			if row1 != nil || row2 != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, rowNextDx, width, stride)
			}
			if !same0 && at0Row != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, ax0, width, stride)
			}
			if skipRow != nil {
				safeEnd = min(safeEnd, skipWidth&^7)
			}
			if safeStart >= safeEnd {
				safeStart = gbw
				safeEnd = gbw
			}
		} else {
			safeStart = gbw
			safeEnd = gbw
		}
		w := int32(0)
		for ; w < safeStart; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx | getPixelFromRow(at0Row, w+ax0, width)<<atShift
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			curHist = (curHist << 1) | uint16(bVal)
			baseCtx = (baseCtx<<1)&ctxMask | getPixelFromRow(row2, w+rowNextDx, width)<<r2Shift | getPixelFromRow(row1, w+rowNextDx, width)<<r1Shift | uint32(bVal)
		}
		for w < safeEnd {
			index := w >> 3
			var skipByte byte
			if skipRow != nil {
				skipByte = skipRow[index]
			}
			var win1, win2 uint16
			if row1 != nil {
				win1 = loadRowWindow(row1, w+rowNextDx)
			}
			if row2 != nil {
				win2 = loadRowWindow(row2, w+rowNextDx)
			}
			if skipByte == 0xff {
				curHist <<= 8
				if opt == 1 {
					baseCtx = (uint32(win2>>8)&0x0f)<<9 | (uint32(win1>>8)&0x1f)<<4
				} else {
					baseCtx = (uint32(win2>>8)&0x07)<<7 | (uint32(win1>>8)&0x0f)<<3
				}
				w += 8
				continue
			}
			if complete {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			var atW0 uint16
			if !same0 && at0Row != nil {
				atW0 = loadRowWindow(at0Row, w+ax0)
			}
			var outByte byte
			if skipByte == 0 {
				if same0 {
					for range 8 {
						context := baseCtx | uint32((curHist>>dist0)&1)<<atShift
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						curHist = (curHist << 1) | uint16(bVal)
						baseCtx = (baseCtx<<1)&ctxMask | uint32(win2>>15)<<r2Shift | uint32(win1>>15)<<r1Shift | uint32(bVal)
						win1 <<= 1
						win2 <<= 1
					}
				} else {
					for range 8 {
						context := baseCtx | uint32(atW0>>15)<<atShift
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						curHist = (curHist << 1) | uint16(bVal)
						baseCtx = (baseCtx<<1)&ctxMask | uint32(win2>>15)<<r2Shift | uint32(win1>>15)<<r1Shift | uint32(bVal)
						win1 <<= 1
						win2 <<= 1
						atW0 <<= 1
					}
				}
			} else {
				for range 8 {
					bVal := 0
					if skipByte&0x80 == 0 {
						var atBit uint32
						if same0 {
							atBit = uint32((curHist >> dist0) & 1)
						} else {
							atBit = uint32(atW0 >> 15)
						}
						context := baseCtx | atBit<<atShift
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
					}
					outByte = (outByte << 1) | byte(bVal)
					curHist = (curHist << 1) | uint16(bVal)
					baseCtx = (baseCtx<<1)&ctxMask | uint32(win2>>15)<<r2Shift | uint32(win1>>15)<<r1Shift | uint32(bVal)
					win1 <<= 1
					win2 <<= 1
					atW0 <<= 1
					skipByte <<= 1
				}
			}
			if outByte != 0 {
				row[index] = outByte
			}
			w += 8
		}
		for ; w < gbw; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx | getPixelFromRow(at0Row, w+ax0, width)<<atShift
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			baseCtx = (baseCtx<<1)&ctxMask | getPixelFromRow(row2, w+rowNextDx, width)<<r2Shift | getPixelFromRow(row1, w+rowNextDx, width)<<r1Shift | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}

// decodeTemplate3Unopt 按指定的自适应像素位置解码模板3
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate3Unopt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	ax0, ay0 := g.GBAT[0], g.GBAT[1]
	canWindow := !(ay0 > 0 || (ay0 == 0 && ax0 >= 0))
	same0 := ay0 == 0 && ax0 >= -7 && ax0 <= -1
	dist0 := uint(-ax0 - 1)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	gbw := int32(g.GBW)
	width := img.width
	stride := img.stride
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			cx := &gbContexts[0x0195]
			st := cx.state
			a -= uint32(arithStates[st])
			var bit int
			if a <= cLimit {
				var shift uint32
				bit, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
				a <<= shift & 15
				if shift <= ct {
					c <<= shift & 15
					ct -= shift
				} else {
					c, ct = decoder.renormBytes(c, ct, shift)
				}
				cLimit = max(uint32(c>>32), defaultAShifted-1)
			} else {
				bit = int(st & 1)
			}
			if bit != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		row := img.row(h)
		row1 := img.row(h - 1)
		at0Row := img.row(h + ay0)
		var skipRow []byte
		var skipWidth int32
		if hasSkip {
			skipRow = g.SKIP.row(h)
			skipWidth = g.SKIP.width
		}
		baseCtx := (getPixelFromRow(row1, 1, width) | getPixelFromRow(row1, 0, width)<<1) << 5
		var curHist uint16
		safeStart := int32(0)
		safeEnd := int32(0)
		if canWindow {
			safeEnd = gbw &^ 7
			if row1 != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, 2, width, stride)
			}
			if !same0 && at0Row != nil {
				safeStart, safeEnd = clampWindowRange(safeStart, safeEnd, ax0, width, stride)
			}
			if skipRow != nil {
				safeEnd = min(safeEnd, skipWidth&^7)
			}
			if safeStart >= safeEnd {
				safeStart = gbw
				safeEnd = gbw
			}
		} else {
			safeStart = gbw
			safeEnd = gbw
		}
		w := int32(0)
		for ; w < safeStart; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx | getPixelFromRow(at0Row, w+ax0, width)<<4
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			curHist = (curHist << 1) | uint16(bVal)
			baseCtx = (baseCtx<<1)&0x03ce | getPixelFromRow(row1, w+2, width)<<5 | uint32(bVal)
		}
		for w < safeEnd {
			index := w >> 3
			var skipByte byte
			if skipRow != nil {
				skipByte = skipRow[index]
			}
			var win1 uint16
			if row1 != nil {
				win1 = loadRowWindow(row1, w+2)
			}
			if skipByte == 0xff {
				curHist <<= 8
				baseCtx = (uint32(win1>>8) & 0x1f) << 5
				w += 8
				continue
			}
			if complete {
				decoder.saveRegs(a, c, ct, cLimit)
				return JBig2SegmentError
			}
			var atW0 uint16
			if !same0 && at0Row != nil {
				atW0 = loadRowWindow(at0Row, w+ax0)
			}
			var outByte byte
			if skipByte == 0 {
				if same0 {
					for range 8 {
						context := baseCtx | uint32((curHist>>dist0)&1)<<4
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						curHist = (curHist << 1) | uint16(bVal)
						baseCtx = (baseCtx<<1)&0x03ce | uint32(win1>>15)<<5 | uint32(bVal)
						win1 <<= 1
					}
				} else {
					for range 8 {
						context := baseCtx | uint32(atW0>>15)<<4
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						var bVal int
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
						outByte = (outByte << 1) | byte(bVal)
						curHist = (curHist << 1) | uint16(bVal)
						baseCtx = (baseCtx<<1)&0x03ce | uint32(win1>>15)<<5 | uint32(bVal)
						win1 <<= 1
						atW0 <<= 1
					}
				}
			} else {
				for range 8 {
					bVal := 0
					if skipByte&0x80 == 0 {
						var atBit uint32
						if same0 {
							atBit = uint32((curHist >> dist0) & 1)
						} else {
							atBit = uint32(atW0 >> 15)
						}
						context := baseCtx | atBit<<4
						cx := &gbContexts[context]
						st := cx.state
						a -= uint32(arithStates[st])
						if a <= cLimit {
							var shift uint32
							bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
							a <<= shift & 15
							if shift <= ct {
								c <<= shift & 15
								ct -= shift
							} else {
								c, ct = decoder.renormBytes(c, ct, shift)
							}
							cLimit = max(uint32(c>>32), defaultAShifted-1)
						} else {
							bVal = int(st & 1)
						}
					}
					outByte = (outByte << 1) | byte(bVal)
					curHist = (curHist << 1) | uint16(bVal)
					baseCtx = (baseCtx<<1)&0x03ce | uint32(win1>>15)<<5 | uint32(bVal)
					win1 <<= 1
					atW0 <<= 1
					skipByte <<= 1
				}
			}
			if outByte != 0 {
				row[index] = outByte
			}
			w += 8
		}
		for ; w < gbw; w++ {
			bVal := 0
			if skipRow == nil || getPixelFromRow(skipRow, w, skipWidth) == 0 {
				if complete {
					decoder.saveRegs(a, c, ct, cLimit)
					return JBig2SegmentError
				}
				context := baseCtx | getPixelFromRow(at0Row, w+ax0, width)<<4
				cx := &gbContexts[context]
				st := cx.state
				a -= uint32(arithStates[st])
				if a <= cLimit {
					var shift uint32
					bVal, a, c, shift = arithStep(cx, st, arithStates[st], a, c)
					a <<= shift & 15
					if shift <= ct {
						c <<= shift & 15
						ct -= shift
					} else {
						c, ct = decoder.renormBytes(c, ct, shift)
					}
					cLimit = max(uint32(c>>32), defaultAShifted-1)
				} else {
					bVal = int(st & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			baseCtx = (baseCtx<<1)&0x03ce | getPixelFromRow(row1, w+2, width)<<5 | uint32(bVal)
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	return JBig2SegmentParseComplete
}
