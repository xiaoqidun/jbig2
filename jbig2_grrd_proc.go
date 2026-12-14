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
	"context"
	"encoding/binary"
	"errors"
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
	budget        *decodeBudget
}

// NewGRRDProc 创建通用细化区域解码器
// 返回: *GRRDProc 通用细化区域解码器
func NewGRRDProc() *GRRDProc {
	return &GRRDProc{}
}

// Decode 解码通用细化区域
// grContexts在模板0时为8192项，模板1时为1024项，解码过程中更新上下文
// 入参: arithDecoder 算术解码器, grContexts 细化上下文
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) Decode(arithDecoder *ArithDecoder, grContexts []ArithCtx) (*Image, error) {
	return g.decodeInto(arithDecoder, grContexts, nil)
}

// decodeInto 解码通用细化区域，尺寸一致时复用目标图像
// 入参: arithDecoder 算术解码器, grContexts 上下文, reuse 复用图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeInto(arithDecoder *ArithDecoder, grContexts []ArithCtx, reuse *Image) (*Image, error) {
	if err := checkContext(g.ctx); err != nil {
		return nil, err
	}
	if g.GRW > JBig2MaxImageSize || g.GRH > JBig2MaxImageSize {
		return nil, errors.New("image size too large")
	}
	if g.GRREFERENCE == nil {
		return nil, errors.New("reference image is nil")
	}
	if _, err := g.budget.checkImage(int32(g.GRW), int32(g.GRH), false); err != nil {
		return nil, err
	}
	grReg := reuseImage(reuse, int32(g.GRW), int32(g.GRH))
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
	if g.GRW > JBig2MaxImageSize || g.GRH > JBig2MaxImageSize {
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
	if len(contexts) < 8192 {
		return nil, errors.New("insufficient refinement contexts")
	}
	if g.GRH > 0 && g.GRW > 0 && decoder.IsComplete() {
		return nil, errors.New("decoder complete prematurely")
	}
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, cLimit := decoder.a, decoder.cLimit
	for y := int32(0); y < int32(g.GRH); y++ {
		if y&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.a = a
				decoder.syncStream()
				return nil, err
			}
		}
		for x := int32(0); x < int32(g.GRW); x++ {
			rx, ry := x-g.GRREFERENCEDX, y-g.GRREFERENCEDY
			var context uint32
			for i := int32(0); i < 3; i++ {
				context |= uint32(g.GRREFERENCE.GetPixel(rx+1-i, ry-1)) << uint(i)
				context |= uint32(g.GRREFERENCE.GetPixel(rx+1-i, ry)) << uint(i+3)
			}
			context |= uint32(g.GRREFERENCE.GetPixel(rx+1, ry-1)) << 6
			context |= uint32(g.GRREFERENCE.GetPixel(rx, ry-1)) << 7
			context |= uint32(g.GRREFERENCE.GetPixel(rx+int32(g.GRAT[2]), ry+int32(g.GRAT[3]))) << 8
			context |= uint32(img.GetPixel(x-1, y)) << 9
			context |= uint32(img.GetPixel(x+1, y-1)) << 10
			context |= uint32(img.GetPixel(x, y-1)) << 11
			context |= uint32(img.GetPixel(x+int32(g.GRAT[0]), y+int32(g.GRAT[1]))) << 12
			cx := &ctxArr[context&0x1fff]
			a -= arithQeShifted[cx.state]
			var bVal int
			if a <= cLimit {
				bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
			} else {
				bVal = int(cx.state & 1)
			}
			img.SetPixel(x, y, bVal)
		}
	}
	decoder.a = a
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
	a, cLimit := decoder.a, decoder.cLimit
	ltp := 0
	for h := int32(0); h < int32(g.GRH); h++ {
		if h&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.a = a
				decoder.syncStream()
				return nil, err
			}
		}
		if g.TPGRON {
			cx := &ctxArr[0x0010]
			a -= arithQeShifted[cx.state]
			var bit int
			if a <= cLimit {
				bit, a, cLimit = decoder.decodeSlowReg(cx, a)
			} else {
				bit = int(cx.state & 1)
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
		if previousRow == nil || refPreviousRow == nil || refRow == nil || refNextRow == nil || interiorEnd <= interiorStart {
			interiorStart = 0
			interiorEnd = 0
		}
		for w := int32(0); w < width; {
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
						a -= arithQeShifted[cx.state]
						var bVal int
						if a <= cLimit {
							bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
						} else {
							bVal = int(cx.state & 1)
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
							a -= arithQeShifted[cx.state]
							if a <= cLimit {
								bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
							} else {
								bVal = int(cx.state & 1)
							}
						}
						outByte = (outByte << 1) | byte(bVal)
						context = ((context << 1) & 0x19b6) | (previousWindow>>3)&0x0400 | uint32(bVal)<<9 |
							uint32((referenceWindow>>41)&0x40) | uint32((referenceWindow>>28)&0x08) | uint32((referenceWindow>>15)&1)
						previousWindow <<= 1
						referenceWindow <<= 1
					}
				}
				row[index] = outByte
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
				a -= arithQeShifted[cx.state]
				if a <= cLimit {
					bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
				} else {
					bVal = int(cx.state & 1)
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
	decoder.a = a
	decoder.syncStream()
	return grReg, nil
}

// loadNarrowRefRow 将带尾部安全填充的窄参考图像指定行按横向偏移加载到uint64高位寄存器
// 入参: refBuf 含尾部填充的参考像素切片, height 参考高度, stride 参考行步长, y 行号, widthMask 有效像素位掩码, refShift 横向位移量
// 返回: uint64 对齐后的参考行位模式
func loadNarrowRefRow(refBuf []byte, height, stride, y int32, widthMask uint64, refShift int32) uint64 {
	if uint32(y) >= uint32(height) {
		return 0
	}
	v := binary.BigEndian.Uint64(refBuf[y*stride:]) & widthMask
	if refShift >= 0 {
		return v << uint(refShift)
	}
	return v >> uint(-refShift)
}

// decodeTemplate0Narrow 使用单行uint64寄存器快路解码无典型预测且宽度不超过56像素的细化模板0
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate0Narrow(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, cLimit := decoder.a, decoder.cLimit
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
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.a = a
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = refNextBits
			refNextBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0+1, refWidthMask, refShift)
		}
		if (prevRowBits | refPrevBits | refCurBits | refNextBits) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := arithQeShifted[st0]; uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					binary.BigEndian.PutUint64(dstBuf[rowOff:], 0)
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
			idx := context & 0x1fff
			cx := &ctxArr[idx]
			st := cx.state
			nextBase := ((idx << 1) & 0x19b6) | (uint32(prevShift>>63) << 10) |
				(uint32(rp>>63)<<6 | uint32(rc>>63)<<3 | uint32(rn>>63))
			prevShift <<= 1
			rp <<= 1
			rc <<= 1
			rn <<= 1
			a -= arithQeShifted[st]
			var bVal int
			if a <= cLimit {
				bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
			} else {
				bVal = int(st & 1)
			}
			outBits = (outBits << 1) | uint64(bVal)
			context = nextBase | uint32(bVal)<<9
		}
		outAligned := outBits << outShift
		binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		prevRowBits = outAligned
	}
	decoder.a = a
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate0NarrowTPGR 使用单行uint64寄存器快路解码启用典型预测且宽度不超过56像素的细化模板0
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate0NarrowTPGR(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[8192]ArithCtx)(contexts)
	a, cLimit := decoder.a, decoder.cLimit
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
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.a = a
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
		a -= arithQeShifted[st]
		var bit int
		if a <= cLimit {
			bit, a, cLimit = decoder.decodeSlowReg(cx, a)
		} else {
			bit = int(st & 1)
		}
		if bit != 0 {
			ltp ^= 1
		}
		if ltp == 0 && (prevRowBits|refPrevBits|refCurBits|refNextBits) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := arithQeShifted[st0]; uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					binary.BigEndian.PutUint64(dstBuf[rowOff:], 0)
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
				a -= arithQeShifted[st]
				var bVal int
				if a <= cLimit {
					bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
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
					a -= arithQeShifted[st]
					if a <= cLimit {
						bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
					} else {
						bVal = int(st & 1)
					}
				}
				outBits = (outBits << 1) | uint64(bVal)
				context = nextBase | uint32(bVal)<<9
			}
		}
		outAligned := outBits << outShift
		binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		prevRowBits = outAligned
	}
	decoder.a = a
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
	a, cLimit := decoder.a, decoder.cLimit
	ltp := 0
	for h := int32(0); h < int32(g.GRH); h++ {
		if h&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.a = a
				decoder.syncStream()
				return nil, err
			}
		}
		if g.TPGRON {
			cx := &ctxArr[0x0008]
			a -= arithQeShifted[cx.state]
			var bit int
			if a <= cLimit {
				bit, a, cLimit = decoder.decodeSlowReg(cx, a)
			} else {
				bit = int(cx.state & 1)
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
		if previousRow == nil || refPreviousRow == nil || refRow == nil || refNextRow == nil {
			interiorEnd = 0
		}
		for w := int32(0); w < width; {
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
						a -= arithQeShifted[cx.state]
						var bVal int
						if a <= cLimit {
							bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
						} else {
							bVal = int(cx.state & 1)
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
							a -= arithQeShifted[cx.state]
							if a <= cLimit {
								bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
							} else {
								bVal = int(cx.state & 1)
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
				row[index] = outByte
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
				a -= arithQeShifted[cx.state]
				if a <= cLimit {
					bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
				} else {
					bVal = int(cx.state & 1)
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
	decoder.a = a
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate1Narrow 使用单行uint64寄存器快路解码无典型预测且宽度不超过56像素的细化模板1
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate1Narrow(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[1024]ArithCtx)(contexts)
	a, cLimit := decoder.a, decoder.cLimit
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
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.a = a
				decoder.syncStream()
				return nil, err
			}
		}
		if h > 0 {
			refPrevBits = refCurBits
			refCurBits = refNextBits
			refNextBits = loadNarrowRefRow(refBuf, refHeight, refStride, h+refY0+1, refWidthMask, refShift)
		}
		if (prevRowBits | refPrevBits | refCurBits | refNextBits) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := arithQeShifted[st0]; uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					binary.BigEndian.PutUint64(dstBuf[rowOff:], 0)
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
			a -= arithQeShifted[st]
			var bVal int
			if a <= cLimit {
				bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
			} else {
				bVal = int(st & 1)
			}
			outBits = (outBits << 1) | uint64(bVal)
			context = nextBase | uint32(bVal)<<6
		}
		outAligned := outBits << outShift
		binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		prevRowBits = outAligned
	}
	decoder.a = a
	decoder.syncStream()
	return grReg, nil
}

// decodeTemplate1NarrowTPGR 使用单行uint64寄存器快路解码启用典型预测且宽度不超过56像素的细化模板1
// 入参: decoder 算术解码器, contexts 上下文, grReg 目标图像
// 返回: *Image 图像, error 错误信息
func (g *GRRDProc) decodeTemplate1NarrowTPGR(decoder *ArithDecoder, contexts []ArithCtx, grReg *Image) (*Image, error) {
	ctxArr := (*[1024]ArithCtx)(contexts)
	a, cLimit := decoder.a, decoder.cLimit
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
	ctx := g.ctx
	rowOff := 0
	for h := int32(0); h < height; h, rowOff = h+1, rowOff+stride {
		if h&63 == 0 {
			if err := checkContext(ctx); err != nil {
				decoder.a = a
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
		a -= arithQeShifted[st]
		var bit int
		if a <= cLimit {
			bit, a, cLimit = decoder.decodeSlowReg(cx, a)
		} else {
			bit = int(st & 1)
		}
		if bit != 0 {
			ltp ^= 1
		}
		if ltp == 0 && (prevRowBits|refPrevBits|refCurBits|refNextBits) == 0 {
			if st0 := ctxArr[0].state; st0&1 == 0 && a > cLimit {
				if qe := arithQeShifted[st0]; uint64(width)*uint64(qe) <= uint64(a-cLimit-1) {
					a -= uint32(width) * qe
					binary.BigEndian.PutUint64(dstBuf[rowOff:], 0)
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
				a -= arithQeShifted[st]
				var bVal int
				if a <= cLimit {
					bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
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
					a -= arithQeShifted[st]
					if a <= cLimit {
						bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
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
		binary.BigEndian.PutUint64(dstBuf[rowOff:], outAligned)
		prevRowBits = outAligned
	}
	decoder.a = a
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
	a, cLimit := decoder.a, decoder.cLimit
	ltp := 0
	width := int32(g.GRW)
	referenceWidth := g.GRREFERENCE.width
	referenceX := -g.GRREFERENCEDX
	for h := int32(0); h < int32(g.GRH); h++ {
		if h&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				decoder.a = a
				decoder.syncStream()
				return nil, err
			}
		}
		if g.TPGRON {
			cx := &ctxArr[0x0010]
			a -= arithQeShifted[cx.state]
			var bit int
			if a <= cLimit {
				bit, a, cLimit = decoder.decodeSlowReg(cx, a)
			} else {
				bit = int(cx.state & 1)
			}
			if bit != 0 {
				ltp ^= 1
			}
		}
		row := grReg.row(h)
		previousRow := grReg.row(h - 1)
		adaptiveRow := grReg.row(h + int32(g.GRAT[1]))
		refY := h - g.GRREFERENCEDY
		refPreviousRow := g.GRREFERENCE.row(refY - 1)
		refRow := g.GRREFERENCE.row(refY)
		refNextRow := g.GRREFERENCE.row(refY + 1)
		refAdaptiveRow := g.GRREFERENCE.row(refY + int32(g.GRAT[3]))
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
		for w := int32(0); w < width; w++ {
			bVal := 0
			needDecode := ltp == 0
			if ltp != 0 {
				bVal = int((line4 >> 1) & 1)
				needDecode = (line3|line4|line5) != 0 && (line3&line4&line5) != 0x07
			}
			if needDecode {
				context := line5 | line4<<3 | (line3&0x03)<<6 | line2<<9 | line1<<10
				context |= getPixelFromRow(refAdaptiveRow, referenceX+w+int32(g.GRAT[2]), referenceWidth) << 8
				context |= getPixelFromRow(adaptiveRow, w+int32(g.GRAT[0]), width) << 12
				cx := &ctxArr[context&0x1fff]
				a -= arithQeShifted[cx.state]
				if a <= cLimit {
					bVal, a, cLimit = decoder.decodeSlowReg(cx, a)
				} else {
					bVal = int(cx.state & 1)
				}
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			line1 = ((line1 << 1) | getPixelFromRow(previousRow, w+2, width)) & 0x03
			line2 = uint32(bVal)
			line3 = ((line3 << 1) | getPixelFromRow(refPreviousRow, referenceX+w+2, referenceWidth)) & 0x07
			line4 = ((line4 << 1) | getPixelFromRow(refRow, referenceX+w+2, referenceWidth)) & 0x07
			line5 = ((line5 << 1) | getPixelFromRow(refNextRow, referenceX+w+2, referenceWidth)) & 0x07
		}
	}
	decoder.a = a
	decoder.syncStream()
	return grReg, nil
}
