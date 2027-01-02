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
	"math/bits"
)

// GRRDProc 通用细化区域的解码参数
type GRRDProc struct {
	GRTEMPLATE    bool
	TPGRON        bool
	GRW           uint32
	GRH           uint32
	GRREFERENCEDX int32
	GRREFERENCEDY int32
	GRREFERENCE   *Image
	GRAT          [4]int8
	ctx           context.Context
}

// NewGRRDProc 创建通用细化区域解码器
// 返回: *GRRDProc 通用细化区域解码器
func NewGRRDProc() *GRRDProc {
	return &GRRDProc{}
}

// loadBits64 从行字节切片按任意起始位偏移加载连续64位至uint64高位对齐寄存器
// 入参: row 行数据切片, startBit 起始位偏移
// 返回: uint64 连续64位像素
func loadBits64(row []byte, startBit int32) uint64 {
	byteIdx := startBit >> 3
	shift := uint(startBit & 7)
	if shift == 0 {
		return binary.BigEndian.Uint64(row[byteIdx:])
	}
	return (binary.BigEndian.Uint64(row[byteIdx:]) << shift) | (uint64(row[byteIdx+8]) >> (8 - shift))
}

// clampBits64Range 约束8像素对齐起始坐标区间，确保64位滑窗访问严格落在行有效像素与字节边界内
// 入参: start 当前起始下界, maxStart 当前最大合法起始列, offset 相对当前列的位偏移, width 有效像素宽度, rowBytes 行字节长度
// 返回: int32 约束后起始下界, int32 约束后最大合法起始列
func clampBits64Range(start, maxStart, offset, width, rowBytes int32) (int32, int32) {
	if minX := (-int64(offset) + 7) &^ 7; minX > int64(start) {
		start = int32(minX)
	}
	byteLimit := int64(rowBytes)*8 - 72 - int64(offset)
	if offset&7 == 0 {
		byteLimit = int64(rowBytes)*8 - 64 - int64(offset)
	}
	end := min(int64(width)-64-int64(offset), byteLimit)
	if end < int64(maxStart) {
		maxStart = int32(end)
	}
	return start, maxStart
}

// loadRef67 从参考行按起始位加载左邻域64位、中心64位、右邻域64位及末尾3位
// 入参: row 参考行字节切片, startBit 起始位偏移
// 返回: uint64 左邻域64位, uint64 中心64位, uint64 右邻域64位, uint64 末尾3位
func loadRef67(row []byte, startBit int32) (uint64, uint64, uint64, uint64) {
	byteIdx := startBit >> 3
	shift := uint(startBit & 7)
	hi := binary.BigEndian.Uint64(row[byteIdx:])
	lo := uint64(binary.BigEndian.Uint16(row[byteIdx+8:]))
	left := (hi << shift) | (lo >> (16 - shift))
	tail3 := (lo >> (13 - shift)) & 7
	cur := (left << 1) | ((tail3 >> 2) & 1)
	right := (left << 2) | ((tail3 >> 1) & 3)
	return left, cur, right, tail3
}

// loadNarrowRefRow 将带尾部安全填充的窄参考图像指定行按横向偏移加载到uint64高位寄存器
// 入参: refBuf 含尾部填充的参考像素切片, height 参考高度, stride 参考行步长, y 行号, widthMask 有效像素位掩码, refShift 横向位移量
// 返回: uint64 对齐后的参考行位模式
func loadNarrowRefRow(refBuf []byte, height, stride, y int32, widthMask uint64, refShift int32) uint64 {
	if uint32(y) >= uint32(height) {
		return 0
	}
	v := binary.BigEndian.Uint64(refBuf[int(y)*int(stride):]) & widthMask
	if refShift >= 0 {
		return v << uint(refShift)
	}
	return v >> uint(-refShift)
}

// Decode 解码通用细化区域
// grContexts在模板0时为8192项，模板1时为1024项，解码过程中更新上下文
// 入参: arithDecoder 算术解码器, grContexts 细化上下文
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) Decode(arithDecoder *ArithDecoder, grContexts []ArithCtx) (*Image, error) {
	if err := checkContext(g.ctx); err != nil {
		return nil, err
	}
	if g.GRW > math.MaxInt32 || g.GRH > math.MaxInt32 {
		return nil, errors.New("image size too large")
	}
	if g.GRREFERENCE == nil {
		return nil, errors.New("reference image is nil")
	}
	grReg := NewImage(int32(g.GRW), int32(g.GRH))
	if grReg == nil {
		return nil, errors.New("failed to create image")
	}
	return g.decodeWithTarget(arithDecoder, grContexts, grReg)
}

// decodeIntoClean 将通用细化区域解码到已清零且尺寸匹配的目标图像
// 入参: arithDecoder 算术解码器, grContexts 上下文, dst 已清零目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeIntoClean(arithDecoder *ArithDecoder, grContexts []ArithCtx, dst *Image) (*Image, error) {
	if err := checkContext(g.ctx); err != nil {
		return nil, err
	}
	if g.GRW > math.MaxInt32 || g.GRH > math.MaxInt32 {
		return nil, errors.New("image size too large")
	}
	if g.GRREFERENCE == nil || dst == nil {
		return nil, errors.New("reference image is nil")
	}
	return g.decodeWithTarget(arithDecoder, grContexts, dst)
}

// decodeWithTarget 按模板分派到对应的细化解码路径
// 入参: arithDecoder 算术解码器, grContexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeWithTarget(arithDecoder *ArithDecoder, grContexts []ArithCtx, grReg *Image) (*Image, error) {
	if !g.GRTEMPLATE {
		if g.GRAT[0] == -1 && g.GRAT[1] == -1 && g.GRAT[2] == -1 && g.GRAT[3] == -1 {
			return g.decodeTemplate0OptTarget(arithDecoder, grContexts, grReg)
		}
		return g.decodeTemplate0CustomTarget(arithDecoder, grContexts, grReg)
	}
	return g.decodeTemplate1OptTarget(arithDecoder, grContexts, grReg)
}

// decodeReferenceTemplate0Into 将参考软件重复上行细化模板解码到指定图像
// 入参: decoder 算术解码器, contexts 上下文, img 已清零目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeReferenceTemplate0Into(decoder *ArithDecoder, contexts []ArithCtx, img *Image) (*Image, error) {
	if err := checkContext(g.ctx); err != nil {
		return nil, err
	}
	if img == nil {
		return nil, errors.New("failed to create image")
	}
	if g.GRREFERENCE == nil {
		return nil, errors.New("reference image is nil")
	}
	if len(contexts) < 8192 {
		return nil, errors.New("insufficient refinement contexts")
	}
	if g.GRH > 0 && g.GRW > 0 && decoder.IsComplete() {
		return nil, errors.New("decoder complete prematurely")
	}
	width := int32(g.GRW)
	height := int32(g.GRH)
	ref := g.GRREFERENCE
	refWidth := ref.width
	refX := -g.GRREFERENCEDX
	defaultAT := g.GRAT[0] == -1 && g.GRAT[1] == -1 && g.GRAT[2] == -1 && g.GRAT[3] == -1
	if defaultAT && width > 0 && width <= 56 && width == img.width && height <= img.height &&
		refWidth > 0 && refWidth <= 56 && refX >= -2 && refX <= 2 &&
		cap(ref.data) >= len(ref.data)+imageTailPadding &&
		cap(img.data) >= len(img.data)+imageTailPadding {
		return g.decodeReferenceTemplate0Narrow(decoder, contexts, img)
	}
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	imgWidth := img.width
	inBounds := width <= imgWidth && height <= img.height
	atX0, atY0 := int32(g.GRAT[0]), int32(g.GRAT[1])
	atX1, atY1 := int32(g.GRAT[2]), int32(g.GRAT[3])
	for y := int32(0); y < height; y++ {
		if y&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		row := img.row(y)
		prevRow := img.row(y - 1)
		refY := y - g.GRREFERENCEDY
		refPrevRow := ref.row(refY - 1)
		refRow := ref.row(refY)
		if defaultAT && inBounds {
			rp3 := getPixelFromRow(refPrevRow, refX+1, refWidth) |
				getPixelFromRow(refPrevRow, refX, refWidth)<<1 |
				getPixelFromRow(refPrevRow, refX-1, refWidth)<<2
			rc3 := getPixelFromRow(refRow, refX+1, refWidth) |
				getPixelFromRow(refRow, refX, refWidth)<<1 |
				getPixelFromRow(refRow, refX-1, refWidth)<<2
			context := getPixelFromRow(prevRow, 1, imgWidth)<<10 |
				getPixelFromRow(prevRow, 0, imgWidth)<<11 |
				rp3<<6 | rc3<<3 | rp3
			safeStart := max(int32(0), (-refX-2+7)&^7)
			safeEnd := int32(0)
			wideStart := max(int32(0), (1-refX+7)&^7)
			wideEnd := int32(0)
			if prevRow != nil && refPrevRow != nil && refRow != nil {
				safeEnd = min(min(imgWidth-9, int32(len(prevRow))*8-8), min(refWidth-refX-9, int32(len(refRow))*8-10-refX))
				wideEnd = min(min(width-65, int32(len(prevRow))*8-65), min(refWidth-refX-65, int32(len(refRow))*8-71-refX))
			}
			for x := int32(0); x < width; {
				if x&7 == 0 && x >= wideStart && x < wideEnd {
					idx := x >> 3
					prevCur := binary.BigEndian.Uint64(prevRow[idx:])
					prevNextByte := prevRow[idx+8]
					rpL, rp0, rpR, rpTail3 := loadRef67(refPrevRow, refX+x-1)
					rcL, rc0, rcR, rcTail3 := loadRef67(refRow, refX+x-1)
					prevLeftBit := uint64((context >> 12) & 1)
					curLeftBit := uint64((context >> 9) & 1)
					prevL := (prevLeftBit << 63) | (prevCur >> 1)
					prevR := (prevCur << 1) | uint64(prevNextByte>>7)
					if (curLeftBit | prevL | prevCur | prevR | rpL | rp0 | rpR | rcL | rc0 | rcR) == 0 {
						if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
							if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[st0>>1]))>>31) >> 6; maxWords > 0 {
								skipped := uint32(1)
								x += 64
								for skipped < maxWords && x < wideEnd {
									nIdx := x >> 3
									nPrevCur := binary.BigEndian.Uint64(prevRow[nIdx:])
									nPrevNext := prevRow[nIdx+8]
									if nPrevCur != 0 || nPrevNext&0x80 != 0 {
										break
									}
									nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPrevRow, refX+x-1)
									nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, refX+x-1)
									if (nrpL | nrp0 | nrpR | nrcL | nrc0 | nrcR) != 0 {
										break
									}
									prevNextByte = nPrevNext
									rpTail3 = nrpTail3
									rcTail3 = nrcTail3
									x += 64
									skipped++
								}
								a -= (skipped << 6) * uint32(arithStates[st0])
								prev3 := uint64(prevNextByte >> 6)
								context = uint32(prev3)<<10 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rpTail3)
								continue
							}
						}
					} else if curLeftBit == 1 && (prevL&prevCur&prevR&rpL&rp0&rpR&rcL&rc0&rcR) == ^uint64(0) {
						if st1 := ctxArr[0x1fff].state; st1&1 != 0 && a > cLimit {
							if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[st1>>1]))>>31) >> 6; maxWords > 0 {
								binary.LittleEndian.PutUint64(row[idx:], ^uint64(0))
								skipped := uint32(1)
								x += 64
								for skipped < maxWords && x < wideEnd {
									nIdx := x >> 3
									nPrevCur := binary.BigEndian.Uint64(prevRow[nIdx:])
									nPrevNext := prevRow[nIdx+8]
									if nPrevCur != ^uint64(0) || nPrevNext&0x80 == 0 {
										break
									}
									nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPrevRow, refX+x-1)
									nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, refX+x-1)
									if (nrpL & nrp0 & nrpR & nrcL & nrc0 & nrcR) != ^uint64(0) {
										break
									}
									binary.LittleEndian.PutUint64(row[nIdx:], ^uint64(0))
									prevNextByte = nPrevNext
									rpTail3 = nrpTail3
									rcTail3 = nrcTail3
									x += 64
									skipped++
								}
								a -= (skipped << 6) * uint32(arithStates[st1])
								prev3 := 4 | uint64(prevNextByte>>6)
								context = uint32(prev3)<<10 | 1<<9 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rpTail3)
								continue
							}
						}
					}
					prevWin := (prevCur << 2) | uint64(prevNextByte>>6)
					rpWin := (rp0 << 2) | (rpTail3 & 3)
					rcWin := (rc0 << 2) | (rcTail3 & 3)
					var outWord uint64
					for range 8 {
						if context == 0 && (prevWin|rpWin|rcWin)>>56 == 0 {
							if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
								if qe := uint32(arithStates[st0]); qe <= (a-cLimit-1)>>3 {
									a -= qe << 3
									outWord <<= 8
									prevWin <<= 8
									rpWin <<= 8
									rcWin <<= 8
									continue
								}
							}
						} else if context == 0x1fff && (prevWin&rpWin&rcWin)>>56 == 0xff {
							if st1 := ctxArr[0x1fff].state; st1&1 != 0 && a > cLimit {
								if qe := uint32(arithStates[st1]); qe <= (a-cLimit-1)>>3 {
									a -= qe << 3
									outWord = (outWord << 8) | 0xff
									prevWin <<= 8
									rpWin <<= 8
									rcWin <<= 8
									continue
								}
							}
						}
						for range 8 {
							ctxIdx := context & 0x1fff
							cx := &ctxArr[ctxIdx]
							st := cx.state
							rpBit := uint32(rpWin >> 63)
							nextBase := ((ctxIdx << 1) & 0x19b6) | uint32(prevWin>>63)<<10 | rpBit<<6 | uint32(rcWin>>63)<<3 | rpBit
							prevWin <<= 1
							rpWin <<= 1
							rcWin <<= 1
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
							context = nextBase | uint32(bVal)<<9
						}
					}
					if outWord != 0 {
						binary.BigEndian.PutUint64(row[idx:], outWord)
					}
					x += 64
					continue
				}
				if x&7 == 0 && x >= safeStart && x < safeEnd {
					index := x >> 3
					prevWin := (uint16(prevRow[index])<<8 | uint16(prevRow[index+1])) << 2
					refNext := refX + x + 2
					refIdx := refNext >> 3
					refShift := uint(refNext & 7)
					rpWin := (uint16(refPrevRow[refIdx])<<8 | uint16(refPrevRow[refIdx+1])) << refShift
					rcWin := (uint16(refRow[refIdx])<<8 | uint16(refRow[refIdx+1])) << refShift
					var outByte byte
					for range 8 {
						idx := context & 0x1fff
						cx := &ctxArr[idx]
						st := cx.state
						rpBit := uint32(rpWin >> 15)
						nextBase := ((idx << 1) & 0x19b6) | uint32(prevWin>>15)<<10 | rpBit<<6 | uint32(rcWin>>15)<<3 | rpBit
						prevWin <<= 1
						rpWin <<= 1
						rcWin <<= 1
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
						context = nextBase | uint32(bVal)<<9
					}
					if outByte != 0 {
						row[index] = outByte
					}
					x += 8
					continue
				}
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
				if bVal != 0 {
					setPixelInRow(row, x)
				}
				rpBit := getPixelFromRow(refPrevRow, refX+x+2, refWidth)
				context = ((context << 1) & 0x19b6) |
					getPixelFromRow(prevRow, x+2, imgWidth)<<10 | uint32(bVal)<<9 |
					rpBit<<6 | getPixelFromRow(refRow, refX+x+2, refWidth)<<3 | rpBit
				x++
			}
			continue
		}
		atRow := img.row(y + atY0)
		refAtRow := ref.row(refY + atY1)
		line1 := getPixelFromRow(prevRow, 1, imgWidth) | getPixelFromRow(prevRow, 0, imgWidth)<<1
		var line2 uint32
		line3 := getPixelFromRow(refPrevRow, refX+1, refWidth) |
			getPixelFromRow(refPrevRow, refX, refWidth)<<1 |
			getPixelFromRow(refPrevRow, refX-1, refWidth)<<2
		line4 := getPixelFromRow(refRow, refX+1, refWidth) |
			getPixelFromRow(refRow, refX, refWidth)<<1 |
			getPixelFromRow(refRow, refX-1, refWidth)<<2
		sameRowAT := atY0 == 0 && atX0 < 0 && atX0 >= -64
		canWide := inBounds && row != nil && prevRow != nil && refPrevRow != nil && refRow != nil && (atY0 < 0 || (atY0 == 0 && atX0 < 0))
		wideStart := int32(0)
		wideMax := int32(-1)
		if canWide {
			wideMax = min(width-64, int32(len(row))*8-64)
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, 2, imgWidth, int32(len(prevRow)))
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, refX+2, refWidth, int32(len(refPrevRow)))
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, refX+2, refWidth, int32(len(refRow)))
			if atRow != nil && !sameRowAT {
				wideStart, wideMax = clampBits64Range(wideStart, wideMax, atX0, imgWidth, int32(len(atRow)))
			}
			if refAtRow != nil {
				wideStart, wideMax = clampBits64Range(wideStart, wideMax, refX+atX1, refWidth, int32(len(refAtRow)))
			}
		}
		var curHist uint64
		at0Dist := uint(-atX0 - 1)
		for x := int32(0); x < width; {
			if x&7 == 0 && x >= wideStart && x <= wideMax {
				prevWin := loadBits64(prevRow, x+2)
				rpWin := loadBits64(refPrevRow, refX+x+2)
				rcWin := loadBits64(refRow, refX+x+2)
				var atWin, refAtWin uint64
				if atRow != nil && !sameRowAT {
					atWin = loadBits64(atRow, x+atX0)
				}
				if refAtRow != nil {
					refAtWin = loadBits64(refAtRow, refX+x+atX1)
				}
				var outWord uint64
				for range 64 {
					var at0Bit uint32
					if sameRowAT {
						at0Bit = uint32((curHist >> at0Dist) & 1)
					} else {
						at0Bit = uint32(atWin >> 63)
						atWin <<= 1
					}
					context := line3 | line4<<3 | (line3&0x03)<<6 | line2<<9 | line1<<10 |
						uint32(refAtWin>>63)<<8 | at0Bit<<12
					refAtWin <<= 1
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
					outWord = (outWord << 1) | uint64(bVal)
					curHist = (curHist << 1) | uint64(bVal)
					line1 = ((line1 << 1) | uint32(prevWin>>63)) & 0x03
					line2 = uint32(bVal)
					line3 = ((line3 << 1) | uint32(rpWin>>63)) & 0x07
					line4 = ((line4 << 1) | uint32(rcWin>>63)) & 0x07
					prevWin <<= 1
					rpWin <<= 1
					rcWin <<= 1
				}
				if outWord != 0 {
					binary.BigEndian.PutUint64(row[x>>3:], outWord)
				}
				x += 64
				continue
			}
			context := line3 | line4<<3 | (line3&0x03)<<6 | line2<<9 | line1<<10 |
				getPixelFromRow(refAtRow, refX+x+atX1, refWidth)<<8 |
				getPixelFromRow(atRow, x+atX0, imgWidth)<<12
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
			if row != nil && x < imgWidth {
				if bVal != 0 {
					setPixelInRow(row, x)
				}
				line2 = uint32(bVal)
				curHist = (curHist << 1) | uint64(bVal)
			} else {
				line2 = 0
				curHist <<= 1
			}
			line1 = ((line1 << 1) | getPixelFromRow(prevRow, x+2, imgWidth)) & 0x03
			line3 = ((line3 << 1) | getPixelFromRow(refPrevRow, refX+x+2, refWidth)) & 0x07
			line4 = ((line4 << 1) | getPixelFromRow(refRow, refX+x+2, refWidth)) & 0x07
			x++
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return img, nil
}

// decodeReferenceTemplate0Narrow 使用单行uint64寄存器快路解码宽度不超过56像素的参考重复上行细化模板
// 入参: decoder 算术解码器, contexts 上下文, img 已清零目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeReferenceTemplate0Narrow(decoder *ArithDecoder, contexts []ArithCtx, img *Image) (*Image, error) {
	ctx := g.ctx
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	width := int32(g.GRW)
	height := int32(g.GRH)
	stride := int(img.stride)
	dstCur := img.data[:len(img.data)+imageTailPadding]
	ref := g.GRREFERENCE
	refBuf := ref.data[:len(ref.data)+imageTailPadding]
	refHeight := ref.height
	refStride := ref.stride
	refWidthMask := ^uint64(0) << uint(64-ref.width)
	refShift := -g.GRREFERENCEDX - 1
	refY0 := -g.GRREFERENCEDY
	refPrevBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0-1, refWidthMask, refShift)
	refCurBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0, refWidthMask, refShift)
	var prevRowBits uint64
	outShift := uint(64 - width)
	row3x3Mask := ^uint64(0) << uint(62-width)
	for h := int32(0); h < height; h, dstCur = h+1, dstCur[stride:] {
		if h&63 == 63 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0, refWidthMask, refShift)
		}
		if (prevRowBits | ((refPrevBits | refCurBits) & row3x3Mask)) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[st0]); uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					prevRowBits = 0
					continue
				}
			}
		}
		rp3 := uint32(refPrevBits >> 61)
		rc3 := uint32(refCurBits >> 61)
		context := uint32(prevRowBits>>62)<<10 | rp3<<6 | rc3<<3 | rp3
		prevShift := prevRowBits << 2
		rp := refPrevBits << 3
		rc := refCurBits << 3
		outBits := uint64(1) << uint(63-width)
		for int64(outBits) >= 0 {
			cx := &ctxArr[context&0x1fff]
			st := cx.state
			rpBit := uint32(rp >> 63)
			nextBase := ((context << 1) & 0x19b6) | (uint32(prevShift>>63) << 10) |
				(rpBit<<6 | uint32(rc>>63)<<3 | rpBit)
			prevShift <<= 1
			rp <<= 1
			rc <<= 1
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
			context = nextBase | uint32(bVal)<<9
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstCur, outAligned)
		}
		prevRowBits = outAligned
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return img, nil
}

// decodeTemplate0OptTarget 使用固定自适应像素位置向目标图像解码细化模板0
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate0OptTarget(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	if len(contexts) < 8192 {
		return nil, errors.New("insufficient refinement contexts")
	}
	if g.GRH > 0 && (g.TPGRON || g.GRW > 0) && decoder.IsComplete() {
		return nil, errors.New("decoder complete prematurely")
	}
	width := int32(g.GRW)
	referenceWidth := g.GRREFERENCE.width
	referenceX := -g.GRREFERENCEDX
	if width > 0 && width <= 56 && referenceWidth > 0 && referenceWidth <= 56 && referenceX >= -2 && referenceX <= 2 &&
		cap(g.GRREFERENCE.data) >= len(g.GRREFERENCE.data)+imageTailPadding &&
		cap(grReg.data) >= len(grReg.data)+imageTailPadding {
		if g.TPGRON {
			return g.decodeTemplate0NarrowTPGR(decoder, contexts, grReg)
		}
		return g.decodeTemplate0Narrow(decoder, contexts, grReg)
	}
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	ltp := 0
	for h := int32(0); h < int32(g.GRH); h++ {
		if h&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if g.TPGRON {
			cx := &ctxArr[0x0010]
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
		row := grReg.row(h)
		previousRow := grReg.row(h - 1)
		refY := h - g.GRREFERENCEDY
		refPreviousRow := g.GRREFERENCE.row(refY - 1)
		refRow := g.GRREFERENCE.row(refY)
		refNextRow := g.GRREFERENCE.row(refY + 1)
		context := getPixelFromRow(previousRow, 1, width) << 10
		context |= getPixelFromRow(previousRow, 0, width) << 11
		context |= getPixelFromRow(refPreviousRow, referenceX+1, referenceWidth) << 6
		context |= getPixelFromRow(refPreviousRow, referenceX, referenceWidth) << 7
		context |= getPixelFromRow(refPreviousRow, referenceX-1, referenceWidth) << 8
		context |= getPixelFromRow(refRow, referenceX+1, referenceWidth) << 3
		context |= getPixelFromRow(refRow, referenceX, referenceWidth) << 4
		context |= getPixelFromRow(refRow, referenceX-1, referenceWidth) << 5
		context |= getPixelFromRow(refNextRow, referenceX+1, referenceWidth)
		context |= getPixelFromRow(refNextRow, referenceX, referenceWidth) << 1
		context |= getPixelFromRow(refNextRow, referenceX-1, referenceWidth) << 2
		interiorStart := int32(0)
		interiorEnd := width - 2
		if start := -referenceX - 2; start > interiorStart {
			interiorStart = start
		}
		if end := referenceWidth - referenceX - 2; end < interiorEnd {
			interiorEnd = end
		}
		wideStart := max(int32(0), (1-referenceX+7)&^7)
		var wideEnd int32
		if previousRow == nil || refPreviousRow == nil || refRow == nil || refNextRow == nil || interiorEnd <= interiorStart {
			interiorStart = 0
			interiorEnd = 0
		} else {
			wideEnd = min(width-65, min(referenceWidth-referenceX-65, int32(len(refRow))*8-71-referenceX))
		}
		for w := int32(0); w < width; {
			if w&7 == 0 && w >= wideStart && w < wideEnd {
				idx := w >> 3
				prevCur := binary.BigEndian.Uint64(previousRow[idx:])
				prevNextByte := previousRow[idx+8]
				rpL, rp0, rpR, rpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
				rcL, rc0, rcR, rcTail3 := loadRef67(refRow, referenceX+w-1)
				rnL, rn0, rnR, rnTail3 := loadRef67(refNextRow, referenceX+w-1)
				if ltp != 0 {
					orAll := rpL | rp0 | rpR | rcL | rc0 | rcR | rnL | rn0 | rnR
					andAll := rpL & rp0 & rpR & rcL & rc0 & rcR & rnL & rn0 & rnR
					if orAll == 0 {
						w += 64
						for w < wideEnd {
							nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
							nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
							nrnL, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
							if (nrpL | nrp0 | nrpR | nrcL | nrc0 | nrcR | nrnL | nrn0 | nrnR) != 0 {
								break
							}
							rpTail3 = nrpTail3
							rcTail3 = nrcTail3
							rnTail3 = nrnTail3
							w += 64
						}
						lastIdx := (w - 64) >> 3
						prev3 := (uint64(previousRow[lastIdx+7]&1) << 2) | uint64(previousRow[lastIdx+8]>>6)
						context = uint32(prev3)<<10 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
						continue
					}
					if andAll == ^uint64(0) {
						binary.LittleEndian.PutUint64(row[idx:], ^uint64(0))
						w += 64
						for w < wideEnd {
							nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
							nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
							nrnL, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
							if (nrpL & nrp0 & nrpR & nrcL & nrc0 & nrcR & nrnL & nrn0 & nrnR) != ^uint64(0) {
								break
							}
							binary.LittleEndian.PutUint64(row[w>>3:], ^uint64(0))
							rpTail3 = nrpTail3
							rcTail3 = nrcTail3
							rnTail3 = nrnTail3
							w += 64
						}
						lastIdx := (w - 64) >> 3
						prev3 := (uint64(previousRow[lastIdx+7]&1) << 2) | uint64(previousRow[lastIdx+8]>>6)
						context = uint32(prev3)<<10 | 1<<9 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
						continue
					}
					need := orAll &^ andAll
					prevLeftBit := uint64((context >> 12) & 1)
					curLeftBit := uint64((context >> 9) & 1)
					prevL := (prevLeftBit << 63) | (prevCur >> 1)
					var outTop32, curMidBit uint64
					if needHi := need & 0xffffffff00000000; needHi != 0 {
						outHi := (curLeftBit << 63) | (rc0 >> 1)
						for needHi != 0 {
							sh2 := 61 - uint(bits.LeadingZeros64(needHi))
							needHi &^= uint64(4) << sh2
							ctxIdx := ((prevL>>sh2)&7)<<10 | ((outHi>>(sh2+2))&1)<<9 |
								((rpL>>sh2)&7)<<6 | ((rcL>>sh2)&7)<<3 | ((rnL >> sh2) & 7)
							cx := &ctxArr[ctxIdx]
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
							sh1 := sh2 + 1
							outHi = (outHi &^ (uint64(1) << sh1)) | (uint64(bVal) << sh1)
						}
						outTop32 = (outHi << 1) & 0xffffffff00000000
						curMidBit = (outHi >> 31) & 1
					} else {
						outTop32 = rc0 & 0xffffffff00000000
						curMidBit = (rc0 >> 32) & 1
					}
					var out uint64
					if needLo := need << 32; needLo != 0 {
						prevL2 := (prevCur << 31) | (uint64(prevNextByte) << 23)
						rpL2 := (rp0 << 31) | (((rpTail3 >> 1) & 1) << 30)
						rcL2 := (rc0 << 31) | (((rcTail3 >> 1) & 1) << 30)
						rnL2 := (rn0 << 31) | (((rnTail3 >> 1) & 1) << 30)
						outLo := (curMidBit << 63) | ((rc0 << 31) & 0x7fffffff80000000)
						for needLo != 0 {
							sh2 := 61 - uint(bits.LeadingZeros64(needLo))
							needLo &^= uint64(4) << sh2
							ctxIdx := ((prevL2>>sh2)&7)<<10 | ((outLo>>(sh2+2))&1)<<9 |
								((rpL2>>sh2)&7)<<6 | ((rcL2>>sh2)&7)<<3 | ((rnL2 >> sh2) & 7)
							cx := &ctxArr[ctxIdx]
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
							sh1 := sh2 + 1
							outLo = (outLo &^ (uint64(1) << sh1)) | (uint64(bVal) << sh1)
						}
						out = outTop32 | ((outLo >> 31) & 0xffffffff)
					} else {
						out = outTop32 | (rc0 & 0xffffffff)
					}
					if out != 0 {
						binary.BigEndian.PutUint64(row[idx:], out)
					}
					prev3 := ((prevCur & 1) << 2) | uint64(prevNextByte>>6)
					context = uint32(prev3)<<10 | uint32(out&1)<<9 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
					w += 64
					continue
				}
				prevLeftBit := uint64((context >> 12) & 1)
				curLeftBit := uint64((context >> 9) & 1)
				prevL := (prevLeftBit << 63) | (prevCur >> 1)
				prevR := (prevCur << 1) | uint64(prevNextByte>>7)
				if (curLeftBit | prevL | prevCur | prevR | rpL | rp0 | rpR | rcL | rc0 | rcR | rnL | rn0 | rnR) == 0 {
					if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
						if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[st0>>1]))>>31) >> 6; maxWords > 0 {
							skipped := uint32(1)
							w += 64
							for skipped < maxWords && w < wideEnd {
								nIdx := w >> 3
								nPrevCur := binary.BigEndian.Uint64(previousRow[nIdx:])
								nPrevNext := previousRow[nIdx+8]
								if nPrevCur != 0 || nPrevNext&0x80 != 0 {
									break
								}
								nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
								nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
								nrnL, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
								if (nrpL | nrp0 | nrpR | nrcL | nrc0 | nrcR | nrnL | nrn0 | nrnR) != 0 {
									break
								}
								prevNextByte = nPrevNext
								rpTail3 = nrpTail3
								rcTail3 = nrcTail3
								rnTail3 = nrnTail3
								w += 64
								skipped++
							}
							a -= (skipped << 6) * uint32(arithStates[st0])
							prev3 := uint64(prevNextByte >> 6)
							context = uint32(prev3)<<10 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
							continue
						}
					}
				} else if curLeftBit == 1 && (prevL&prevCur&prevR&rpL&rp0&rpR&rcL&rc0&rcR&rnL&rn0&rnR) == ^uint64(0) {
					if st1 := ctxArr[0x1fff].state; st1&1 != 0 && a > cLimit {
						if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[st1>>1]))>>31) >> 6; maxWords > 0 {
							binary.LittleEndian.PutUint64(row[idx:], ^uint64(0))
							skipped := uint32(1)
							w += 64
							for skipped < maxWords && w < wideEnd {
								nIdx := w >> 3
								nPrevCur := binary.BigEndian.Uint64(previousRow[nIdx:])
								nPrevNext := previousRow[nIdx+8]
								if nPrevCur != ^uint64(0) || nPrevNext&0x80 == 0 {
									break
								}
								nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
								nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
								nrnL, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
								if (nrpL & nrp0 & nrpR & nrcL & nrc0 & nrcR & nrnL & nrn0 & nrnR) != ^uint64(0) {
									break
								}
								binary.LittleEndian.PutUint64(row[nIdx:], ^uint64(0))
								prevNextByte = nPrevNext
								rpTail3 = nrpTail3
								rcTail3 = nrcTail3
								rnTail3 = nrnTail3
								w += 64
								skipped++
							}
							a -= (skipped << 6) * uint32(arithStates[st1])
							prev3 := 4 | uint64(prevNextByte>>6)
							context = uint32(prev3)<<10 | 1<<9 | uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
							continue
						}
					}
				}
				prevWin := (prevCur << 2) | uint64(prevNextByte>>6)
				refPrev := (rp0 << 2) | (rpTail3 & 3)
				refCur := (rc0 << 2) | (rcTail3 & 3)
				refNext := (rn0 << 2) | (rnTail3 & 3)
				var outWord uint64
				for range 8 {
					if context == 0 && (prevWin|refPrev|refCur|refNext)>>56 == 0 {
						if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
							if qe := uint32(arithStates[st0]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								outWord <<= 8
								prevWin <<= 8
								refPrev <<= 8
								refCur <<= 8
								refNext <<= 8
								continue
							}
						}
					} else if context == 0x1fff && (prevWin&refPrev&refCur&refNext)>>56 == 0xff {
						if st1 := ctxArr[0x1fff].state; st1&1 != 0 && a > cLimit {
							if qe := uint32(arithStates[st1]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								outWord = (outWord << 8) | 0xff
								prevWin <<= 8
								refPrev <<= 8
								refCur <<= 8
								refNext <<= 8
								continue
							}
						}
					}
					for range 8 {
						cx := &ctxArr[context&0x1fff]
						st := cx.state
						nextBase := ((context << 1) & 0x19b6) | uint32(prevWin>>63)<<10 |
							uint32(refPrev>>63)<<6 | uint32(refCur>>63)<<3 | uint32(refNext>>63)
						prevWin <<= 1
						refPrev <<= 1
						refCur <<= 1
						refNext <<= 1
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
						context = nextBase | uint32(bVal)<<9
					}
				}
				if outWord != 0 {
					binary.BigEndian.PutUint64(row[idx:], outWord)
				}
				w += 64
				continue
			}
			if w&7 == 0 && w >= interiorStart && w+8 < interiorEnd {
				index := w >> 3
				previousWindow := uint32(previousRow[index])<<8 | uint32(previousRow[index+1])
				referenceNext := referenceX + w + 2
				referenceIndex := referenceNext >> 3
				referenceWindow := uint64(refPreviousRow[referenceIndex])<<40 | uint64(refPreviousRow[referenceIndex+1])<<32 |
					uint64(refRow[referenceIndex])<<24 | uint64(refRow[referenceIndex+1])<<16 |
					uint64(refNextRow[referenceIndex])<<8 | uint64(refNextRow[referenceIndex+1])
				referenceWindow <<= uint(referenceNext & 7)
				var outByte byte
				if ltp == 0 {
					for range 8 {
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
						context = ((context << 1) & 0x19b6) | (previousWindow>>3)&0x0400 | uint32(bVal)<<9 |
							uint32((referenceWindow>>41)&0x40) | uint32((referenceWindow>>28)&0x08) | uint32((referenceWindow>>15)&1)
						previousWindow <<= 1
						referenceWindow <<= 1
					}
				} else {
					for range 8 {
						pixels := context & 0x01ff
						bVal := int((context >> 4) & 1)
						if pixels != 0 && pixels != 0x01ff {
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
						context = ((context << 1) & 0x19b6) | (previousWindow>>3)&0x0400 | uint32(bVal)<<9 |
							uint32((referenceWindow>>41)&0x40) | uint32((referenceWindow>>28)&0x08) | uint32((referenceWindow>>15)&1)
						previousWindow <<= 1
						referenceWindow <<= 1
					}
				}
				if outByte != 0 {
					row[index] = outByte
				}
				w += 8
				continue
			}
			bVal := 0
			needDecode := ltp == 0
			if ltp != 0 {
				pixels := context & 0x01ff
				bVal = int((context >> 4) & 1)
				needDecode = pixels != 0 && pixels != 0x01ff
			}
			if needDecode {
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
			var previousNext, refPreviousNext, refNext, refNextNext uint32
			referenceNext := referenceX + w + 2
			if uint32(w-interiorStart) < uint32(interiorEnd-interiorStart) {
				previousNext = getPixelFromRowUnchecked(previousRow, w+2)
				refPreviousNext = getPixelFromRowUnchecked(refPreviousRow, referenceNext)
				refNext = getPixelFromRowUnchecked(refRow, referenceNext)
				refNextNext = getPixelFromRowUnchecked(refNextRow, referenceNext)
			} else {
				previousNext = getPixelFromRow(previousRow, w+2, width)
				refPreviousNext = getPixelFromRow(refPreviousRow, referenceNext, referenceWidth)
				refNext = getPixelFromRow(refRow, referenceNext, referenceWidth)
				refNextNext = getPixelFromRow(refNextRow, referenceNext, referenceWidth)
			}
			context = ((context << 1) & 0x19b6) | previousNext<<10 | uint32(bVal)<<9 |
				refPreviousNext<<6 | refNext<<3 | refNextNext
			w++
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate0Narrow 使用单行uint64寄存器快路解码无典型预测且宽度不超过56像素的细化模板0
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate0Narrow(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctx := g.ctx
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	width := int32(g.GRW)
	height := int32(g.GRH)
	stride := int(grReg.stride)
	dstCur := grReg.data[:len(grReg.data)+imageTailPadding]
	ref := g.GRREFERENCE
	refBuf := ref.data[:len(ref.data)+imageTailPadding]
	refHeight := ref.height
	refStride := ref.stride
	refWidthMask := ^uint64(0) << uint(64-ref.width)
	refShift := -g.GRREFERENCEDX - 1
	refY0 := -g.GRREFERENCEDY
	refPrevBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0-1, refWidthMask, refShift)
	refCurBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0, refWidthMask, refShift)
	refNextBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0+1, refWidthMask, refShift)
	var prevRowBits uint64
	outShift := uint(64 - width)
	row3x3Mask := ^uint64(0) << uint(62-width)
	for h := int32(0); h < height; h, dstCur = h+1, dstCur[stride:] {
		if h&63 == 63 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = refNextBits
			refNextBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0+1, refWidthMask, refShift)
		}
		if (prevRowBits | ((refPrevBits | refCurBits | refNextBits) & row3x3Mask)) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[st0]); uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					prevRowBits = 0
					continue
				}
			}
		}
		prevShift := prevRowBits
		context := uint32(prevShift>>62)<<10 | uint32(refPrevBits>>61)<<6 | uint32(refCurBits>>61)<<3 | uint32(refNextBits>>61)
		prevShift <<= 2
		rp := refPrevBits << 3
		rc := refCurBits << 3
		rn := refNextBits << 3
		outBits := uint64(1) << uint(63-width)
		for int64(outBits) >= 0 {
			cx := &ctxArr[context&0x1fff]
			st := cx.state
			nextBase := ((context << 1) & 0x19b6) | (uint32(prevShift>>63) << 10) |
				(uint32(rp>>63)<<6 | uint32(rc>>63)<<3 | uint32(rn>>63))
			prevShift <<= 1
			rp <<= 1
			rc <<= 1
			rn <<= 1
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
			context = nextBase | uint32(bVal)<<9
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstCur, outAligned)
		}
		prevRowBits = outAligned
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate0NarrowTPGR 使用单行uint64寄存器快路解码启用典型预测且宽度不超过56像素的细化模板0
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate0NarrowTPGR(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	ltp := 0
	width := int32(g.GRW)
	height := int32(g.GRH)
	stride := int(grReg.stride)
	dstBuf := grReg.data[:len(grReg.data)+imageTailPadding]
	ref := g.GRREFERENCE
	refBuf := ref.data[:len(ref.data)+imageTailPadding]
	refHeight := ref.height
	refStride := ref.stride
	refWidthMask := ^uint64(0) << uint(64-ref.width)
	refShift := -g.GRREFERENCEDX - 1
	refY0 := -g.GRREFERENCEDY
	refPrevBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0-1, refWidthMask, refShift)
	refCurBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0, refWidthMask, refShift)
	refNextBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0+1, refWidthMask, refShift)
	var prevRowBits uint64
	outShift := uint(64 - width)
	row3x3Mask := ^uint64(0) << uint(62-width)
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = refNextBits
			refNextBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0+1, refWidthMask, refShift)
		}
		cx := &ctxArr[0x0010]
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
		if ltp != 0 {
			if (refPrevBits|refCurBits|refNextBits)&row3x3Mask == 0 {
				prevRowBits = 0
				continue
			}
			if (refPrevBits & refCurBits & refNextBits & row3x3Mask) == row3x3Mask {
				outAligned := ^uint64(0) << outShift
				binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
				prevRowBits = outAligned
				continue
			}
		} else if (prevRowBits | ((refPrevBits | refCurBits | refNextBits) & row3x3Mask)) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[st0]); uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					prevRowBits = 0
					continue
				}
			}
		}
		prevShift := prevRowBits
		context := uint32(prevShift>>62)<<10 | uint32(refPrevBits>>61)<<6 | uint32(refCurBits>>61)<<3 | uint32(refNextBits>>61)
		prevShift <<= 2
		rp := refPrevBits << 3
		rc := refCurBits << 3
		rn := refNextBits << 3
		outBits := uint64(1) << uint(63-width)
		if ltp == 0 {
			for int64(outBits) >= 0 {
				idx := context & 0x1fff
				cx := &ctxArr[idx]
				st := cx.state
				nextBase := ((idx << 1) & 0x19b6) | (uint32(prevShift>>63) << 10) |
					(uint32(rp>>63)<<6 | uint32(rc>>63)<<3 | uint32(rn>>63))
				prevShift <<= 1
				rp <<= 1
				rc <<= 1
				rn <<= 1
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
				context = nextBase | uint32(bVal)<<9
			}
		} else {
			for int64(outBits) >= 0 {
				pixels := context & 0x01ff
				bVal := int((context >> 4) & 1)
				idx := context & 0x1fff
				nextBase := ((idx << 1) & 0x19b6) | (uint32(prevShift>>63) << 10) |
					(uint32(rp>>63)<<6 | uint32(rc>>63)<<3 | uint32(rn>>63))
				prevShift <<= 1
				rp <<= 1
				rc <<= 1
				rn <<= 1
				if pixels != 0 && pixels != 0x01ff {
					cx := &ctxArr[idx]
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
				outBits = (outBits << 1) | uint64(bVal)
				context = nextBase | uint32(bVal)<<9
			}
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		}
		prevRowBits = outAligned
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate1OptTarget 使用字节窗口和滚动上下文向目标图像解码细化模板1
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate1OptTarget(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	if len(contexts) < 1024 {
		return nil, errors.New("insufficient refinement contexts")
	}
	if g.GRH > 0 && (g.TPGRON || g.GRW > 0) && decoder.IsComplete() {
		return nil, errors.New("decoder complete prematurely")
	}
	width := int32(g.GRW)
	referenceWidth := g.GRREFERENCE.width
	referenceX := -g.GRREFERENCEDX
	if width > 0 && width <= 56 && referenceWidth > 0 && referenceWidth <= 56 && referenceX >= -2 && referenceX <= 2 &&
		cap(g.GRREFERENCE.data) >= len(g.GRREFERENCE.data)+imageTailPadding &&
		cap(grReg.data) >= len(grReg.data)+imageTailPadding {
		if g.TPGRON {
			return g.decodeTemplate1NarrowTPGR(decoder, contexts, grReg)
		}
		return g.decodeTemplate1Narrow(decoder, contexts, grReg)
	}
	ctxArr := (*[1024]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	ltp := 0
	for h := int32(0); h < int32(g.GRH); h++ {
		if h&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if g.TPGRON {
			cx := &ctxArr[0x0008]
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
		row := grReg.row(h)
		previousRow := grReg.row(h - 1)
		refY := h - g.GRREFERENCEDY
		refPreviousRow := g.GRREFERENCE.row(refY - 1)
		refRow := g.GRREFERENCE.row(refY)
		refNextRow := g.GRREFERENCE.row(refY + 1)
		refPrev0 := getPixelFromRow(refPreviousRow, referenceX, referenceWidth)
		refRowP1 := getPixelFromRow(refRow, referenceX+1, referenceWidth)
		refRow0 := getPixelFromRow(refRow, referenceX, referenceWidth)
		refRowM1 := getPixelFromRow(refRow, referenceX-1, referenceWidth)
		refNextP1 := getPixelFromRow(refNextRow, referenceX+1, referenceWidth)
		refNext0 := getPixelFromRow(refNextRow, referenceX, referenceWidth)
		context := getPixelFromRow(previousRow, 1, width) << 7
		context |= getPixelFromRow(previousRow, 0, width) << 8
		context |= refPrev0 << 5
		context |= refRowP1 << 2
		context |= refRow0 << 3
		context |= refRowM1 << 4
		context |= refNextP1
		context |= refNext0 << 1
		var refMask uint32
		if ltp != 0 {
			refMask = getPixelFromRow(refPreviousRow, referenceX+1, referenceWidth)<<6 |
				refPrev0<<7 |
				getPixelFromRow(refPreviousRow, referenceX-1, referenceWidth)<<8 |
				refRowP1<<3 | refRow0<<4 | refRowM1<<5 |
				refNextP1 | refNext0<<1 |
				getPixelFromRow(refNextRow, referenceX-1, referenceWidth)<<2
		}
		interiorStart := max(int32(0), -referenceX-1)
		interiorEnd := min(width-2, referenceWidth-referenceX-2)
		wideStart := max(int32(0), (1-referenceX+7)&^7)
		var wideEnd int32
		if previousRow == nil || refPreviousRow == nil || refRow == nil || refNextRow == nil {
			interiorEnd = 0
		} else {
			wideEnd = min(width-65, min(referenceWidth-referenceX-65, int32(len(refRow))*8-71-referenceX))
		}
		for w := int32(0); w < width; {
			if w&7 == 0 && w >= wideStart && w < wideEnd {
				idx := w >> 3
				prevCur := binary.BigEndian.Uint64(previousRow[idx:])
				prevNextByte := previousRow[idx+8]
				rpL, rp0, rpR, rpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
				rcL, rc0, rcR, rcTail3 := loadRef67(refRow, referenceX+w-1)
				rnL, rn0, rnR, rnTail3 := loadRef67(refNextRow, referenceX+w-1)
				if ltp != 0 {
					orAll := rpL | rp0 | rpR | rcL | rc0 | rcR | rnL | rn0 | rnR
					andAll := rpL & rp0 & rpR & rcL & rc0 & rcR & rnL & rn0 & rnR
					if orAll == 0 {
						w += 64
						for w < wideEnd {
							nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
							nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
							nrnL, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
							if (nrpL | nrp0 | nrpR | nrcL | nrc0 | nrcR | nrnL | nrn0 | nrnR) != 0 {
								break
							}
							rpTail3 = nrpTail3
							rcTail3 = nrcTail3
							rnTail3 = nrnTail3
							w += 64
						}
						lastIdx := (w - 64) >> 3
						prev3 := (uint64(previousRow[lastIdx+7]&1) << 2) | uint64(previousRow[lastIdx+8]>>6)
						context = uint32(prev3)<<7 | uint32((rpTail3>>1)&1)<<5 | uint32(rcTail3)<<2 | uint32(rnTail3&3)
						refMask = uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
						continue
					}
					if andAll == ^uint64(0) {
						binary.LittleEndian.PutUint64(row[idx:], ^uint64(0))
						w += 64
						for w < wideEnd {
							nrpL, nrp0, nrpR, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
							nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
							nrnL, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
							if (nrpL & nrp0 & nrpR & nrcL & nrc0 & nrcR & nrnL & nrn0 & nrnR) != ^uint64(0) {
								break
							}
							binary.LittleEndian.PutUint64(row[w>>3:], ^uint64(0))
							rpTail3 = nrpTail3
							rcTail3 = nrcTail3
							rnTail3 = nrnTail3
							w += 64
						}
						lastIdx := (w - 64) >> 3
						prev3 := (uint64(previousRow[lastIdx+7]&1) << 2) | uint64(previousRow[lastIdx+8]>>6)
						context = uint32(prev3)<<7 | 1<<6 | uint32((rpTail3>>1)&1)<<5 | uint32(rcTail3)<<2 | uint32(rnTail3&3)
						refMask = uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
						continue
					}
					need := orAll &^ andAll
					prevLeftBit := uint64((context >> 9) & 1)
					curLeftBit := uint64((context >> 6) & 1)
					prevL := (prevLeftBit << 63) | (prevCur >> 1)
					var outTop32, curMidBit uint64
					if needHi := need & 0xffffffff00000000; needHi != 0 {
						outHi := (curLeftBit << 63) | (rc0 >> 1)
						for needHi != 0 {
							sh2 := 61 - uint(bits.LeadingZeros64(needHi))
							needHi &^= uint64(4) << sh2
							ctxIdx := ((prevL>>sh2)&7)<<7 | ((outHi>>(sh2+2))&1)<<6 |
								((rpL>>(sh2+1))&1)<<5 | ((rcL>>sh2)&7)<<2 | ((rnL >> sh2) & 3)
							cx := &ctxArr[ctxIdx]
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
							sh1 := sh2 + 1
							outHi = (outHi &^ (uint64(1) << sh1)) | (uint64(bVal) << sh1)
						}
						outTop32 = (outHi << 1) & 0xffffffff00000000
						curMidBit = (outHi >> 31) & 1
					} else {
						outTop32 = rc0 & 0xffffffff00000000
						curMidBit = (rc0 >> 32) & 1
					}
					var out uint64
					if needLo := need << 32; needLo != 0 {
						prevL2 := (prevCur << 31) | (uint64(prevNextByte) << 23)
						rpL2 := (rp0 << 31) | (((rpTail3 >> 1) & 1) << 30)
						rcL2 := (rc0 << 31) | (((rcTail3 >> 1) & 1) << 30)
						rnL2 := (rn0 << 31) | (((rnTail3 >> 1) & 1) << 30)
						outLo := (curMidBit << 63) | ((rc0 << 31) & 0x7fffffff80000000)
						for needLo != 0 {
							sh2 := 61 - uint(bits.LeadingZeros64(needLo))
							needLo &^= uint64(4) << sh2
							ctxIdx := ((prevL2>>sh2)&7)<<7 | ((outLo>>(sh2+2))&1)<<6 |
								((rpL2>>(sh2+1))&1)<<5 | ((rcL2>>sh2)&7)<<2 | ((rnL2 >> sh2) & 3)
							cx := &ctxArr[ctxIdx]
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
							sh1 := sh2 + 1
							outLo = (outLo &^ (uint64(1) << sh1)) | (uint64(bVal) << sh1)
						}
						out = outTop32 | ((outLo >> 31) & 0xffffffff)
					} else {
						out = outTop32 | (rc0 & 0xffffffff)
					}
					if out != 0 {
						binary.BigEndian.PutUint64(row[idx:], out)
					}
					prev3 := ((prevCur & 1) << 2) | uint64(prevNextByte>>6)
					context = uint32(prev3)<<7 | uint32(out&1)<<6 | uint32((rpTail3>>1)&1)<<5 | uint32(rcTail3)<<2 | uint32(rnTail3&3)
					refMask = uint32(rpTail3)<<6 | uint32(rcTail3)<<3 | uint32(rnTail3)
					w += 64
					continue
				}
				prevLeftBit := uint64((context >> 9) & 1)
				curLeftBit := uint64((context >> 6) & 1)
				prevL := (prevLeftBit << 63) | (prevCur >> 1)
				prevR := (prevCur << 1) | uint64(prevNextByte>>7)
				if (curLeftBit | prevL | prevCur | prevR | rp0 | rcL | rc0 | rcR | rn0 | rnR) == 0 {
					if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
						if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[st0>>1]))>>31) >> 6; maxWords > 0 {
							skipped := uint32(1)
							w += 64
							for skipped < maxWords && w < wideEnd {
								nIdx := w >> 3
								nPrevCur := binary.BigEndian.Uint64(previousRow[nIdx:])
								nPrevNext := previousRow[nIdx+8]
								if nPrevCur != 0 || nPrevNext&0x80 != 0 {
									break
								}
								_, nrp0, _, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
								nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
								_, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
								if (nrp0 | nrcL | nrc0 | nrcR | nrn0 | nrnR) != 0 {
									break
								}
								prevNextByte = nPrevNext
								rpTail3 = nrpTail3
								rcTail3 = nrcTail3
								rnTail3 = nrnTail3
								w += 64
								skipped++
							}
							a -= (skipped << 6) * uint32(arithStates[st0])
							prev3 := uint64(prevNextByte >> 6)
							context = uint32(prev3)<<7 | uint32((rpTail3>>1)&1)<<5 | uint32(rcTail3)<<2 | uint32(rnTail3&3)
							continue
						}
					}
				} else if curLeftBit == 1 && (prevL&prevCur&prevR&rp0&rcL&rc0&rcR&rn0&rnR) == ^uint64(0) {
					if st1 := ctxArr[0x03ff].state; st1&1 != 0 && a > cLimit {
						if maxWords := uint32((uint64((a-cLimit-1)>>16)*uint64(arithQeRecip[st1>>1]))>>31) >> 6; maxWords > 0 {
							binary.LittleEndian.PutUint64(row[idx:], ^uint64(0))
							skipped := uint32(1)
							w += 64
							for skipped < maxWords && w < wideEnd {
								nIdx := w >> 3
								nPrevCur := binary.BigEndian.Uint64(previousRow[nIdx:])
								nPrevNext := previousRow[nIdx+8]
								if nPrevCur != ^uint64(0) || nPrevNext&0x80 == 0 {
									break
								}
								_, nrp0, _, nrpTail3 := loadRef67(refPreviousRow, referenceX+w-1)
								nrcL, nrc0, nrcR, nrcTail3 := loadRef67(refRow, referenceX+w-1)
								_, nrn0, nrnR, nrnTail3 := loadRef67(refNextRow, referenceX+w-1)
								if (nrp0 & nrcL & nrc0 & nrcR & nrn0 & nrnR) != ^uint64(0) {
									break
								}
								binary.LittleEndian.PutUint64(row[nIdx:], ^uint64(0))
								prevNextByte = nPrevNext
								rpTail3 = nrpTail3
								rcTail3 = nrcTail3
								rnTail3 = nrnTail3
								w += 64
								skipped++
							}
							a -= (skipped << 6) * uint32(arithStates[st1])
							prev3 := 4 | uint64(prevNextByte>>6)
							context = uint32(prev3)<<7 | 1<<6 | uint32((rpTail3>>1)&1)<<5 | uint32(rcTail3)<<2 | uint32(rnTail3&3)
							continue
						}
					}
				}
				prevWin := (prevCur << 2) | uint64(prevNextByte>>6)
				refPrev := rpR
				refCur := (rc0 << 2) | (rcTail3 & 3)
				refNext := (rn0 << 2) | (rnTail3 & 3)
				var outWord uint64
				for range 8 {
					if context == 0 && (prevWin|refPrev|refCur|refNext)>>56 == 0 {
						if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
							if qe := uint32(arithStates[st0]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								outWord <<= 8
								prevWin <<= 8
								refPrev <<= 8
								refCur <<= 8
								refNext <<= 8
								continue
							}
						}
					} else if context == 0x03ff && (prevWin&refPrev&refCur&refNext)>>56 == 0xff {
						if st1 := ctxArr[0x03ff].state; st1&1 != 0 && a > cLimit {
							if qe := uint32(arithStates[st1]); qe <= (a-cLimit-1)>>3 {
								a -= qe << 3
								outWord = (outWord << 8) | 0xff
								prevWin <<= 8
								refPrev <<= 8
								refCur <<= 8
								refNext <<= 8
								continue
							}
						}
					}
					for range 8 {
						cx := &ctxArr[context&0x03ff]
						st := cx.state
						nextBase := (context<<1)&0x031a | uint32(prevWin>>63)<<7 |
							uint32(refPrev>>63)<<5 | uint32(refCur>>63)<<2 | uint32(refNext>>63)
						prevWin <<= 1
						refPrev <<= 1
						refCur <<= 1
						refNext <<= 1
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
						context = nextBase | uint32(bVal)<<6
					}
				}
				if outWord != 0 {
					binary.BigEndian.PutUint64(row[idx:], outWord)
				}
				w += 64
				continue
			}
			if w&7 == 0 && w >= interiorStart && w+8 < interiorEnd {
				index := w >> 3
				previousWindow := uint32(previousRow[index])<<8 | uint32(previousRow[index+1])
				referenceNext := referenceX + w + 1
				referenceIndex := referenceNext >> 3
				referenceWindow := uint64(refPreviousRow[referenceIndex])<<40 | uint64(refPreviousRow[referenceIndex+1])<<32 |
					uint64(refRow[referenceIndex])<<24 | uint64(refRow[referenceIndex+1])<<16 |
					uint64(refNextRow[referenceIndex])<<8 | uint64(refNextRow[referenceIndex+1])
				referenceWindow <<= uint(referenceNext & 7)
				var outByte byte
				if ltp == 0 {
					for range 8 {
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
						context = (context<<1)&0x031a | uint32(bVal)<<6 |
							(previousWindow>>13&1)<<7 | uint32(referenceWindow>>47&1)<<5 |
							uint32(referenceWindow>>30&1)<<2 | uint32(referenceWindow>>14&1)
						previousWindow <<= 1
						referenceWindow <<= 1
					}
				} else {
					for range 8 {
						bVal := int((refMask >> 4) & 1)
						if refMask != 0 && refMask != 0x01ff {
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
						refRowBit := uint32(referenceWindow >> 30 & 1)
						refNextBit := uint32(referenceWindow >> 14 & 1)
						context = (context<<1)&0x031a | uint32(bVal)<<6 |
							(previousWindow>>13&1)<<7 | uint32(referenceWindow>>47&1)<<5 |
							refRowBit<<2 | refNextBit
						refMask = (refMask<<1)&0x01b6 |
							uint32(referenceWindow>>46&1)<<6 | refRowBit<<3 | refNextBit
						previousWindow <<= 1
						referenceWindow <<= 1
					}
				}
				if outByte != 0 {
					row[index] = outByte
				}
				w += 8
				continue
			}
			bVal := 0
			needDecode := ltp == 0
			if ltp != 0 {
				bVal = int((refMask >> 4) & 1)
				needDecode = refMask != 0 && refMask != 0x01ff
			}
			if needDecode {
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
			refRowNext2 := getPixelFromRow(refRow, referenceX+w+2, referenceWidth)
			refNextNext2 := getPixelFromRow(refNextRow, referenceX+w+2, referenceWidth)
			context = (context<<1)&0x031a | uint32(bVal)<<6 |
				getPixelFromRow(previousRow, w+2, width)<<7 |
				getPixelFromRow(refPreviousRow, referenceX+w+1, referenceWidth)<<5 |
				refRowNext2<<2 | refNextNext2
			if ltp != 0 {
				refMask = (refMask<<1)&0x01b6 |
					getPixelFromRow(refPreviousRow, referenceX+w+2, referenceWidth)<<6 |
					refRowNext2<<3 | refNextNext2
			}
			w++
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate1Narrow 使用单行uint64寄存器快路解码无典型预测且宽度不超过56像素的细化模板1
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate1Narrow(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[1024]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	width := int32(g.GRW)
	height := int32(g.GRH)
	stride := int(grReg.stride)
	dstBuf := grReg.data[:len(grReg.data)+imageTailPadding]
	ref := g.GRREFERENCE
	refBuf := ref.data[:len(ref.data)+imageTailPadding]
	refHeight := ref.height
	refStride := ref.stride
	refWidthMask := ^uint64(0) << uint(64-ref.width)
	refShift := -g.GRREFERENCEDX - 1
	refY0 := -g.GRREFERENCEDY
	refPrevBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0-1, refWidthMask, refShift)
	refCurBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0, refWidthMask, refShift)
	refNextBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0+1, refWidthMask, refShift)
	var prevRowBits uint64
	outShift := uint(64 - width)
	row3x3Mask := ^uint64(0) << uint(62-width)
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = refNextBits
			refNextBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0+1, refWidthMask, refShift)
		}
		if (prevRowBits | ((refPrevBits | refCurBits | refNextBits) & row3x3Mask)) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[st0]); uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					prevRowBits = 0
					continue
				}
			}
		}
		context := uint32(prevRowBits>>62)<<7 |
			uint32((refPrevBits>>62)&1)<<5 |
			uint32(refCurBits>>61)<<2 |
			uint32((refNextBits>>61)&3)
		prevShift := prevRowBits << 2
		rp1 := refPrevBits << 2
		rc := refCurBits << 3
		rn := refNextBits << 3
		outBits := uint64(1) << uint(63-width)
		for int64(outBits) >= 0 {
			idx := context & 0x03ff
			cx := &ctxArr[idx]
			st := cx.state
			nextBase := ((idx << 1) & 0x031a) | (uint32(prevShift>>63) << 7) |
				(uint32(rp1>>63)<<5 | uint32(rc>>63)<<2 | uint32(rn>>63))
			prevShift <<= 1
			rp1 <<= 1
			rc <<= 1
			rn <<= 1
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
			context = nextBase | uint32(bVal)<<6
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		}
		prevRowBits = outAligned
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate1NarrowTPGR 使用单行uint64寄存器快路解码启用典型预测且宽度不超过56像素的细化模板1
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate1NarrowTPGR(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[1024]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	ltp := 0
	width := int32(g.GRW)
	height := int32(g.GRH)
	stride := int(grReg.stride)
	dstBuf := grReg.data[:len(grReg.data)+imageTailPadding]
	ref := g.GRREFERENCE
	refBuf := ref.data[:len(ref.data)+imageTailPadding]
	refHeight := ref.height
	refStride := ref.stride
	refWidthMask := ^uint64(0) << uint(64-ref.width)
	refShift := -g.GRREFERENCEDX - 1
	refY0 := -g.GRREFERENCEDY
	refPrevBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0-1, refWidthMask, refShift)
	refCurBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0, refWidthMask, refShift)
	refNextBits := loadNarrowRefRow(refBuf, refHeight, refStride, refY0+1, refWidthMask, refShift)
	var prevRowBits uint64
	outShift := uint(64 - width)
	row3x3Mask := ^uint64(0) << uint(62-width)
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = refNextBits
			refNextBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0+1, refWidthMask, refShift)
		}
		cx := &ctxArr[0x0008]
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
		if ltp != 0 {
			if (refPrevBits|refCurBits|refNextBits)&row3x3Mask == 0 {
				prevRowBits = 0
				continue
			}
			if (refPrevBits & refCurBits & refNextBits & row3x3Mask) == row3x3Mask {
				outAligned := ^uint64(0) << outShift
				binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
				prevRowBits = outAligned
				continue
			}
		} else if (prevRowBits | ((refPrevBits | refCurBits | refNextBits) & row3x3Mask)) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := uint32(arithStates[st0]); uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					prevRowBits = 0
					continue
				}
			}
		}
		context := uint32(prevRowBits>>62)<<7 |
			uint32((refPrevBits>>62)&1)<<5 |
			uint32(refCurBits>>61)<<2 |
			uint32((refNextBits>>61)&3)
		prevShift := prevRowBits << 2
		rp1 := refPrevBits << 2
		rc := refCurBits << 3
		rn := refNextBits << 3
		outBits := uint64(1) << uint(63-width)
		if ltp == 0 {
			for int64(outBits) >= 0 {
				idx := context & 0x03ff
				cx := &ctxArr[idx]
				st := cx.state
				nextBase := ((idx << 1) & 0x031a) | (uint32(prevShift>>63) << 7) |
					(uint32(rp1>>63)<<5 | uint32(rc>>63)<<2 | uint32(rn>>63))
				prevShift <<= 1
				rp1 <<= 1
				rc <<= 1
				rn <<= 1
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
				context = nextBase | uint32(bVal)<<6
			}
		} else {
			refMask := uint32(refPrevBits>>61)<<6 | uint32(refCurBits>>61)<<3 | uint32(refNextBits>>61)
			for int64(outBits) >= 0 {
				bVal := int((refMask >> 4) & 1)
				idx := context & 0x03ff
				rcBit := uint32(rc >> 63)
				rnBit := uint32(rn >> 63)
				nextBase := ((idx << 1) & 0x031a) | (uint32(prevShift>>63) << 7) |
					(uint32(rp1>>63)<<5 | rcBit<<2 | rnBit)
				nextMask := (refMask<<1)&0x01b6 | uint32((rp1>>62)&1)<<6 | rcBit<<3 | rnBit
				prevShift <<= 1
				rp1 <<= 1
				rc <<= 1
				rn <<= 1
				if refMask != 0 && refMask != 0x01ff {
					cx := &ctxArr[idx]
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
				outBits = (outBits << 1) | uint64(bVal)
				context = nextBase | uint32(bVal)<<6
				refMask = nextMask
			}
		}
		outAligned := outBits << outShift
		if outAligned != 0 {
			binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		}
		prevRowBits = outAligned
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate0CustomTarget 按指定的自适应像素位置向目标图像解码细化模板0
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate0CustomTarget(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	if len(contexts) < 8192 {
		return nil, errors.New("insufficient refinement contexts")
	}
	if g.GRH > 0 && (g.TPGRON || g.GRW > 0) && decoder.IsComplete() {
		return nil, errors.New("decoder complete prematurely")
	}
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, c, ct, cLimit := decoder.a, decoder.c, decoder.ct, decoder.cLimit
	ltp := 0
	width := int32(g.GRW)
	referenceWidth := g.GRREFERENCE.width
	referenceX := -g.GRREFERENCEDX
	atX0, atY0 := int32(g.GRAT[0]), int32(g.GRAT[1])
	atX1, atY1 := int32(g.GRAT[2]), int32(g.GRAT[3])
	sameRowAT := atY0 == 0 && atX0 < 0 && atX0 >= -64
	at0Dist := uint(-atX0 - 1)
	inBounds := width <= grReg.width
	for h := int32(0); h < int32(g.GRH); h++ {
		if h&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.saveRegs(a, c, ct, cLimit)
				decoder.syncStream()
				return nil, err
			}
		}
		if g.TPGRON {
			cx := &ctxArr[0x0010]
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
		row := grReg.row(h)
		previousRow := grReg.row(h - 1)
		adaptiveRow := grReg.row(h + atY0)
		refY := h - g.GRREFERENCEDY
		refPreviousRow := g.GRREFERENCE.row(refY - 1)
		refRow := g.GRREFERENCE.row(refY)
		refNextRow := g.GRREFERENCE.row(refY + 1)
		refAdaptiveRow := g.GRREFERENCE.row(refY + atY1)
		line1 := getPixelFromRow(previousRow, 1, width)
		line1 |= getPixelFromRow(previousRow, 0, width) << 1
		var line2 uint32
		line3 := getPixelFromRow(refPreviousRow, referenceX+1, referenceWidth)
		line3 |= getPixelFromRow(refPreviousRow, referenceX, referenceWidth) << 1
		line3 |= getPixelFromRow(refPreviousRow, referenceX-1, referenceWidth) << 2
		line4 := getPixelFromRow(refRow, referenceX+1, referenceWidth)
		line4 |= getPixelFromRow(refRow, referenceX, referenceWidth) << 1
		line4 |= getPixelFromRow(refRow, referenceX-1, referenceWidth) << 2
		line5 := getPixelFromRow(refNextRow, referenceX+1, referenceWidth)
		line5 |= getPixelFromRow(refNextRow, referenceX, referenceWidth) << 1
		line5 |= getPixelFromRow(refNextRow, referenceX-1, referenceWidth) << 2
		wideStart := int32(0)
		wideMax := int32(-1)
		if inBounds && row != nil && previousRow != nil && refPreviousRow != nil && refRow != nil && refNextRow != nil &&
			(atY0 < 0 || (atY0 == 0 && atX0 < 0)) {
			wideMax = min(width-64, int32(len(row))*8-64)
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, 2, width, int32(len(previousRow)))
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, referenceX+2, referenceWidth, int32(len(refPreviousRow)))
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, referenceX+2, referenceWidth, int32(len(refRow)))
			wideStart, wideMax = clampBits64Range(wideStart, wideMax, referenceX+2, referenceWidth, int32(len(refNextRow)))
			if adaptiveRow != nil && !sameRowAT {
				wideStart, wideMax = clampBits64Range(wideStart, wideMax, atX0, width, int32(len(adaptiveRow)))
			}
			if refAdaptiveRow != nil {
				wideStart, wideMax = clampBits64Range(wideStart, wideMax, referenceX+atX1, referenceWidth, int32(len(refAdaptiveRow)))
			}
		}
		var curHist uint64
		for w := int32(0); w < width; {
			if w&7 == 0 && w >= wideStart && w <= wideMax {
				prevWin := loadBits64(previousRow, w+2)
				rpWin := loadBits64(refPreviousRow, referenceX+w+2)
				rcWin := loadBits64(refRow, referenceX+w+2)
				rnWin := loadBits64(refNextRow, referenceX+w+2)
				var atWin, refAtWin uint64
				if adaptiveRow != nil && !sameRowAT {
					atWin = loadBits64(adaptiveRow, w+atX0)
				}
				if refAdaptiveRow != nil {
					refAtWin = loadBits64(refAdaptiveRow, referenceX+w+atX1)
				}
				var outWord uint64
				if ltp == 0 {
					for range 64 {
						var at0Bit uint32
						if sameRowAT {
							at0Bit = uint32((curHist >> at0Dist) & 1)
						} else {
							at0Bit = uint32(atWin >> 63)
							atWin <<= 1
						}
						context := line5 | line4<<3 | (line3&0x03)<<6 | line2<<9 | line1<<10 |
							uint32(refAtWin>>63)<<8 | at0Bit<<12
						refAtWin <<= 1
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
						outWord = (outWord << 1) | uint64(bVal)
						curHist = (curHist << 1) | uint64(bVal)
						line1 = ((line1 << 1) | uint32(prevWin>>63)) & 0x03
						line2 = uint32(bVal)
						line3 = ((line3 << 1) | uint32(rpWin>>63)) & 0x07
						line4 = ((line4 << 1) | uint32(rcWin>>63)) & 0x07
						line5 = ((line5 << 1) | uint32(rnWin>>63)) & 0x07
						prevWin <<= 1
						rpWin <<= 1
						rcWin <<= 1
						rnWin <<= 1
					}
				} else {
					for range 64 {
						var at0Bit uint32
						if sameRowAT {
							at0Bit = uint32((curHist >> at0Dist) & 1)
						} else {
							at0Bit = uint32(atWin >> 63)
							atWin <<= 1
						}
						refAtBit := uint32(refAtWin >> 63)
						refAtWin <<= 1
						bVal := int((line4 >> 1) & 1)
						if (line3|line4|line5) != 0 && (line3&line4&line5) != 0x07 {
							context := line5 | line4<<3 | (line3&0x03)<<6 | line2<<9 | line1<<10 |
								refAtBit<<8 | at0Bit<<12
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
						outWord = (outWord << 1) | uint64(bVal)
						curHist = (curHist << 1) | uint64(bVal)
						line1 = ((line1 << 1) | uint32(prevWin>>63)) & 0x03
						line2 = uint32(bVal)
						line3 = ((line3 << 1) | uint32(rpWin>>63)) & 0x07
						line4 = ((line4 << 1) | uint32(rcWin>>63)) & 0x07
						line5 = ((line5 << 1) | uint32(rnWin>>63)) & 0x07
						prevWin <<= 1
						rpWin <<= 1
						rcWin <<= 1
						rnWin <<= 1
					}
				}
				if outWord != 0 {
					binary.BigEndian.PutUint64(row[w>>3:], outWord)
				}
				w += 64
				continue
			}
			bVal := 0
			needDecode := ltp == 0
			if ltp != 0 {
				bVal = int((line4 >> 1) & 1)
				needDecode = (line3|line4|line5) != 0 && (line3&line4&line5) != 0x07
			}
			if needDecode {
				context := line5 | line4<<3 | (line3&0x03)<<6 | line2<<9 | line1<<10
				context |= getPixelFromRow(refAdaptiveRow, referenceX+w+atX1, referenceWidth) << 8
				context |= getPixelFromRow(adaptiveRow, w+atX0, width) << 12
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
			curHist = (curHist << 1) | uint64(bVal)
			line1 = ((line1 << 1) | getPixelFromRow(previousRow, w+2, width)) & 0x03
			line2 = uint32(bVal)
			line3 = ((line3 << 1) | getPixelFromRow(refPreviousRow, referenceX+w+2, referenceWidth)) & 0x07
			line4 = ((line4 << 1) | getPixelFromRow(refRow, referenceX+w+2, referenceWidth)) & 0x07
			line5 = ((line5 << 1) | getPixelFromRow(refNextRow, referenceX+w+2, referenceWidth)) & 0x07
			w++
		}
	}
	decoder.saveRegs(a, c, ct, cLimit)
	decoder.syncStream()
	return grReg, nil
}
