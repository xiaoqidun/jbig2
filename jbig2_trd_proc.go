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
	"errors"
	"image"
)

// 文本符号定位参考角常量
const (
	// JBig2CornerBottomLeft 左下角
	JBig2CornerBottomLeft JBig2Corner = 0
	// JBig2CornerTopLeft 左上角
	JBig2CornerTopLeft JBig2Corner = 1
	// JBig2CornerBottomRight 右下角
	JBig2CornerBottomRight JBig2Corner = 2
	// JBig2CornerTopRight 右上角
	JBig2CornerTopRight JBig2Corner = 3
)

// ComposeData 符号组合位置及坐标增量
type ComposeData struct {
	x, y      int32
	increment int32
}

// JBig2Corner 文本符号定位时使用的参考角
type JBig2Corner int

// TRDProc 文本区域的解码参数与状态
type TRDProc struct {
	colorImage         *image.NRGBA64
	colorRuns          []colorRun
	implicitRefinement bool
	SBHUFF             bool
	SBREFINE           bool
	SBRTEMPLATE        bool
	TRANSPOSED         bool
	SBDEFPIXEL         bool
	SBDSOFFSET         int8
	SBSYMCODELEN       uint8
	SBW                uint32
	SBH                uint32
	SBNUMINSTANCES     uint32
	SBSTRIPS           uint32
	SBNUMSYMS          uint32
	SBSYMCODES         []HuffmanCode
	SBSYMS             []*Image
	SBCOMBOP           ComposeOp
	REFCORNER          JBig2Corner
	SBHUFFFS           *HuffmanTable
	SBHUFFDS           *HuffmanTable
	SBHUFFDT           *HuffmanTable
	SBHUFFRDW          *HuffmanTable
	SBHUFFRDH          *HuffmanTable
	SBHUFFRDX          *HuffmanTable
	SBHUFFRDY          *HuffmanTable
	SBHUFFRSIZE        *HuffmanTable
	SBRAT              [4]int8
	fixedSymCodeLen    uint8
	ctx                context.Context
	budget             *decodeBudget
}

// IntDecoderState 整数解码器状态
type IntDecoderState struct {
	IADT, IAFS, IADS, IAIT, IARI *ArithIntDecoder
	IARDW, IARDH, IARDX, IARDY   *ArithIntDecoder
	IAID                         *ArithIaidDecoder
}

// NewTRDProc 创建文本区域解码器
// 返回: *TRDProc 文本区域解码器
func NewTRDProc() *TRDProc {
	return &TRDProc{
		SBSTRIPS: 1,
	}
}

// checkTRDDimension 计算调整后的符号尺寸并检查溢出
// 入参: dimension 原始尺寸, delta 尺寸增量
// 返回: uint32 调整后尺寸, bool 是否在有效范围内
func checkTRDDimension(dimension uint32, delta int32) (uint32, bool) {
	res := int64(dimension) + int64(delta)
	if res < 0 || res > 0xFFFFFFFF {
		return 0, false
	}
	return uint32(res), true
}

// checkTRDReferenceDimension 计算细化参考图像的坐标偏移并检查溢出
// 入参: dimension 尺寸差值, shift 右移位数, offset 基础偏移
// 返回: int32 坐标偏移, bool 是否在有效范围内
func checkTRDReferenceDimension(dimension int32, shift uint32, offset int32) (int32, bool) {
	res := int64(offset) + (int64(dimension) >> shift)
	if res < -2147483648 || res > 2147483647 {
		return 0, false
	}
	return int32(res), true
}

// X 获取符号左上角横坐标
// 返回: int32 横坐标
func (c ComposeData) X() int32 {
	return c.x
}

// Y 获取符号左上角纵坐标
// 返回: int32 纵坐标
func (c ComposeData) Y() int32 {
	return c.y
}

// Increment 获取符号组合后的S方向坐标增量
// 返回: int32 坐标增量
func (c ComposeData) Increment() int32 {
	return c.increment
}

// GetComposeData 计算符号组合位置
// 根据TRANSPOSED和REFCORNER将S、T坐标转换为符号左上角坐标及后续增量
// 入参: SI S方向坐标, TI T方向坐标, WI 符号宽度, HI 符号高度
// 返回: ComposeData 组合位置信息
func (t *TRDProc) GetComposeData(SI, TI int32, WI, HI uint32) ComposeData {
	var results ComposeData
	if !t.TRANSPOSED {
		results.x = SI
		results.y = TI
		if t.REFCORNER == JBig2CornerBottomLeft || t.REFCORNER == JBig2CornerTopLeft {
			results.increment = int32(WI) - 1
		}
	} else {
		results.x = TI
		results.y = SI
		if t.REFCORNER == JBig2CornerTopLeft || t.REFCORNER == JBig2CornerTopRight {
			results.increment = int32(HI) - 1
		}
	}
	switch t.REFCORNER {
	case JBig2CornerBottomLeft:
		results.y -= int32(HI) - 1
	case JBig2CornerBottomRight:
		results.x -= int32(WI) - 1
		results.y -= int32(HI) - 1
	case JBig2CornerTopRight:
		results.x -= int32(WI) - 1
	}
	return results
}

// DecodeHuffman 使用霍夫曼编码解码文本区域
// 入参: stream 位流, grContexts 细化上下文
// 返回: *Image 图像, error 错误信息
func (t *TRDProc) DecodeHuffman(stream *BitStream, grContexts []ArithCtx) (*Image, error) {
	return t.decodeHuffmanInto(stream, grContexts, nil)
}

// decodeHuffmanInto 使用霍夫曼编码将文本区域解码到指定图像
// 入参: stream 位流, grContexts 细化上下文, sbReg 指定图像
// 返回: *Image 图像, error 错误信息
func (t *TRDProc) decodeHuffmanInto(stream *BitStream, grContexts []ArithCtx, sbReg *Image) (*Image, error) {
	if err := checkContext(t.ctx); err != nil {
		return nil, err
	}
	if uint64(t.SBNUMSYMS) > uint64(len(t.SBSYMS)) {
		return nil, errors.New("symbol count exceeds symbol slice")
	}
	if sbReg == nil {
		if t.SBW > JBig2MaxImageSize || t.SBH > JBig2MaxImageSize {
			return nil, errors.New("image size too large")
		}
		if _, err := t.budget.checkImage(int32(t.SBW), int32(t.SBH), false); err != nil {
			return nil, err
		}
		sbReg = NewImage(int32(t.SBW), int32(t.SBH))
		if sbReg == nil {
			return nil, errors.New("failed to create text region image")
		}
		if t.SBDEFPIXEL {
			sbReg.Fill(true)
		}
	}
	decoder := HuffmanDecoder{stream: stream}
	var symbolDecoder *huffmanCodeIndex
	if t.fixedSymCodeLen == 0 {
		idxMem := huffmanTableBaseBytes + uint64(len(t.SBSYMCODES))*8
		if err := t.budget.reserveMemory(idxMem); err != nil {
			return nil, err
		}
		defer t.budget.releaseMemory(idxMem)
		var err error
		symbolDecoder, err = newHuffmanCodeIndex(t.SBSYMCODES)
		if err != nil {
			return nil, err
		}
	}
	var subStream BitStream
	var arithDecoder ArithDecoder
	var refinementImage *Image
	defer func() { releasePooledImage(refinementImage) }()
	stripBits := uint32(ceilLog2(t.SBSTRIPS))
	grrd := GRRDProc{
		GRTEMPLATE: t.SBRTEMPLATE,
		TPGRON:     false,
		GRAT:       t.SBRAT,
		ctx:        t.ctx,
		budget:     t.budget,
	}
	var initialStript int32
	if res := decoder.DecodeAValue(t.SBHUFFDT, &initialStript); res != 0 {
		return nil, errors.New("huffman decode failed for sbhuffdt")
	}
	STRIPT := -int64(initialStript) * int64(t.SBSTRIPS)
	FIRSTS := int64(0)
	NINSTANCES := uint32(0)
	for NINSTANCES < t.SBNUMINSTANCES {
		if err := checkContext(t.ctx); err != nil {
			return nil, err
		}
		var initialDt int32
		if res := decoder.DecodeAValue(t.SBHUFFDT, &initialDt); res != 0 {
			return nil, errors.New("huffman decode failed for sbhuffdt in loop")
		}
		STRIPT += int64(initialDt) * int64(t.SBSTRIPS)
		bFirst := true
		CURS := int64(0)
		for {
			if NINSTANCES&63 == 0 {
				if err := checkContext(t.ctx); err != nil {
					return nil, err
				}
			}
			if bFirst {
				var dfs int32
				if res := decoder.DecodeAValue(t.SBHUFFFS, &dfs); res != 0 {
					return nil, errors.New("huffman decode failed for sbhufffs")
				}
				FIRSTS += int64(dfs)
				CURS = FIRSTS
				bFirst = false
			} else {
				var ids int32
				res := decoder.DecodeAValue(t.SBHUFFDS, &ids)
				if res == JBig2OOB {
					break
				}
				if res != 0 {
					if NINSTANCES >= t.SBNUMINSTANCES {
						break
					}
					return nil, errors.New("huffman decode failed for sbhuffds")
				}
				currDso := int32(t.SBDSOFFSET)
				if currDso >= 16 {
					currDso -= 32
				}
				CURS += int64(ids) + int64(currDso)
			}
			if NINSTANCES >= t.SBNUMINSTANCES {
				break
			}
			CURT := int32(0)
			if t.SBSTRIPS != 1 {
				val, err := stream.ReadNBits(stripBits)
				if err != nil {
					return nil, errors.New("read nbits failed")
				}
				CURT = int32(val)
			}
			TI := int32(STRIPT + int64(CURT))
			var IDI uint32
			if t.fixedSymCodeLen > 0 {
				val, err := stream.ReadNBits(uint32(t.fixedSymCodeLen))
				if err != nil {
					return nil, errors.New("failed to decode symbol id")
				}
				IDI = val
			} else {
				symbolIndex, err := symbolDecoder.Decode(stream)
				if err != nil {
					return nil, errors.New("failed to decode symbol id")
				}
				IDI = uint32(symbolIndex)
			}
			if IDI >= t.SBNUMSYMS || uint64(IDI) >= uint64(len(t.SBSYMS)) {
				return nil, errors.New("idi out of bounds")
			}
			var RI uint32 = 0
			if t.SBREFINE {
				val, err := stream.Read1Bit()
				if err != nil {
					return nil, errors.New("read refine bit failed")
				}
				RI = val
			}
			var IBI *Image
			if RI == 0 {
				IBI = t.SBSYMS[IDI]
			} else {
				var rdwi, rdhi, rdxi, rdyi, uffrsize int32
				if decoder.DecodeAValue(t.SBHUFFRDW, &rdwi) != 0 ||
					decoder.DecodeAValue(t.SBHUFFRDH, &rdhi) != 0 ||
					decoder.DecodeAValue(t.SBHUFFRDX, &rdxi) != 0 ||
					decoder.DecodeAValue(t.SBHUFFRDY, &rdyi) != 0 ||
					decoder.DecodeAValue(t.SBHUFFRSIZE, &uffrsize) != 0 {
					return nil, errors.New("huffman decode refine values failed")
				}
				stream.AlignByte()
				if uffrsize < 0 || uint64(uffrsize) > uint64(stream.GetByteLeft()) {
					return nil, errors.New("invalid refinement size")
				}
				IBOI := t.SBSYMS[IDI]
				if IBOI == nil {
					return nil, errors.New("failed to get iboi")
				}
				WOI, okW := checkTRDDimension(uint32(IBOI.width), rdwi)
				HOI, okH := checkTRDDimension(uint32(IBOI.height), rdhi)
				if !okW || !okH {
					return nil, errors.New("dimension check failed")
				}
				refDX, okDX := checkTRDReferenceDimension(rdwi, 1, rdxi)
				refDY, okDY := checkTRDReferenceDimension(rdhi, 1, rdyi)
				if !okDX || !okDY {
					return nil, errors.New("ref check failed")
				}
				if WOI > JBig2MaxImageSize || HOI > JBig2MaxImageSize {
					return nil, errors.New("image size too large")
				}
				if _, err := t.budget.checkImage(int32(WOI), int32(HOI), false); err != nil {
					return nil, err
				}
				nextRef := reusePooledImage(refinementImage, int32(WOI), int32(HOI))
				if nextRef == nil {
					return nil, errors.New("failed to create image")
				}
				refinementImage = nextRef
				grrd.GRW = WOI
				grrd.GRH = HOI
				grrd.GRREFERENCE = IBOI
				grrd.GRREFERENCEDX = refDX
				grrd.GRREFERENCEDY = refDY
				subStream.reset(stream.GetPointer()[:uffrsize], stream.GetKey(), stream.littleEndian)
				arithDecoder.reset(&subStream)
				var err error
				IBI, err = grrd.decodeIntoClean(&arithDecoder, grContexts, refinementImage)
				if err != nil {
					return nil, err
				}
				stream.AddOffset(uint32(uffrsize))
			}
			if IBI != nil {
				WI := uint32(IBI.width)
				HI := uint32(IBI.height)
				if !t.TRANSPOSED && (t.REFCORNER == JBig2CornerTopRight || t.REFCORNER == JBig2CornerBottomRight) {
					CURS += int64(WI) - 1
				} else if t.TRANSPOSED && (t.REFCORNER == JBig2CornerBottomLeft || t.REFCORNER == JBig2CornerBottomRight) {
					CURS += int64(HI) - 1
				}
				SI := int32(CURS)
				compose := t.GetComposeData(SI, TI, WI, HI)
				IBI.ComposeTo(sbReg, compose.x, compose.y, t.SBCOMBOP)
				if t.colorImage != nil {
					if err := t.paintColorSymbol(IBI, compose.x, compose.y); err != nil {
						return nil, err
					}
				}
				CURS += int64(compose.increment)
			} else if t.colorImage != nil && len(t.colorRuns) > 0 {
				t.colorRuns[0].length--
				if t.colorRuns[0].length == 0 {
					t.colorRuns = t.colorRuns[1:]
				}
			}
			NINSTANCES++
		}
	}
	return sbReg, nil
}

// DecodeArith 使用算术编码解码文本区域
// 复用ids中的非nil解码器，未提供的解码器在本次调用中创建
// 入参: arithDecoder 算术解码器, grContexts 细化上下文, ids 整数解码器状态
// 返回: *Image 图像, error 错误信息
func (t *TRDProc) DecodeArith(arithDecoder *ArithDecoder, grContexts []ArithCtx, ids *IntDecoderState) (*Image, error) {
	return t.decodeArithInto(arithDecoder, grContexts, ids, nil)
}

// decodeArithInto 使用算术编码将文本区域解码到指定图像
// 入参: arithDecoder 算术解码器, grContexts 细化上下文, ids 整数解码器状态, sbReg 指定图像
// 返回: *Image 图像, error 错误信息
func (t *TRDProc) decodeArithInto(arithDecoder *ArithDecoder, grContexts []ArithCtx, ids *IntDecoderState, sbReg *Image) (*Image, error) {
	if err := checkContext(t.ctx); err != nil {
		return nil, err
	}
	if uint64(t.SBNUMSYMS) > uint64(len(t.SBSYMS)) {
		return nil, errors.New("symbol count exceeds symbol slice")
	}
	if arithDecoder == nil || arithDecoder.IsComplete() {
		return nil, errors.New("arith decoder is complete")
	}
	defer arithDecoder.syncStream()
	var pIADT, pIAFS, pIADS, pIAIT, pIARI, pIARDW, pIARDH, pIARDX, pIARDY *ArithIntDecoder
	var pIAID *ArithIaidDecoder
	if ids != nil {
		pIADT = ids.IADT
		pIAFS = ids.IAFS
		pIADS = ids.IADS
		pIAIT = ids.IAIT
		pIARI = ids.IARI
		pIARDW = ids.IARDW
		pIARDH = ids.IARDH
		pIARDX = ids.IARDX
		pIARDY = ids.IARDY
		pIAID = ids.IAID
	}
	if pIADT == nil || pIAFS == nil || pIADS == nil || pIAIT == nil || pIARI == nil ||
		pIARDW == nil || pIARDH == nil || pIARDX == nil || pIARDY == nil || pIAID == nil {
		pooled := acquireTRDArithIntDecoders()
		defer releaseTRDArithIntDecoders(pooled)
		if pIADT == nil {
			pIADT = &pooled.iadt
		}
		if pIAFS == nil {
			pIAFS = &pooled.iafs
		}
		if pIADS == nil {
			pIADS = &pooled.iads
		}
		if pIAIT == nil {
			pIAIT = &pooled.iait
		}
		if pIARI == nil {
			pIARI = &pooled.iari
		}
		if pIARDW == nil {
			pIARDW = &pooled.iardw
		}
		if pIARDH == nil {
			pIARDH = &pooled.iardh
		}
		if pIARDX == nil {
			pIARDX = &pooled.iardx
		}
		if pIARDY == nil {
			pIARDY = &pooled.iardy
		}
		if pIAID == nil {
			if t.SBSYMCODELEN < 64 {
				iaidMem := uint64(1) << t.SBSYMCODELEN
				if err := t.budget.reserveMemory(iaidMem); err != nil {
					return nil, err
				}
				defer t.budget.releaseMemory(iaidMem)
			}
			if err := pooled.iaid.prepare(t.SBSYMCODELEN); err != nil {
				return nil, err
			}
			pIAID = &pooled.iaid
		}
	}
	if sbReg == nil {
		if t.SBW > JBig2MaxImageSize || t.SBH > JBig2MaxImageSize {
			return nil, errors.New("image size too large")
		}
		if _, err := t.budget.checkImage(int32(t.SBW), int32(t.SBH), false); err != nil {
			return nil, err
		}
		sbReg = NewImage(int32(t.SBW), int32(t.SBH))
		if sbReg == nil {
			return nil, errors.New("failed to create text region image")
		}
		if t.SBDEFPIXEL {
			sbReg.Fill(true)
		}
	}
	var initialStript int32
	if res, ok := pIADT.Decode(arithDecoder); !ok {
		return nil, errors.New("failed to decode initial stript")
	} else {
		initialStript = res
	}
	STRIPT := int64(initialStript) * int64(t.SBSTRIPS)
	STRIPT = -STRIPT
	FIRSTS := int64(0)
	NINSTANCES := uint32(0)
	var refinementImage *Image
	defer func() { releasePooledImage(refinementImage) }()
	grrd := GRRDProc{
		GRTEMPLATE: t.SBRTEMPLATE,
		TPGRON:     false,
		GRAT:       t.SBRAT,
		ctx:        t.ctx,
		budget:     t.budget,
	}
	for NINSTANCES < t.SBNUMINSTANCES {
		if err := checkContext(t.ctx); err != nil {
			return nil, err
		}
		var initialDt int32
		if res, ok := pIADT.Decode(arithDecoder); !ok {
			return nil, errors.New("iadt decode failed")
		} else {
			initialDt = res
		}
		STRIPT += int64(initialDt) * int64(t.SBSTRIPS)
		bFirst := true
		CURS := int64(0)
		for {
			if NINSTANCES&63 == 0 {
				if err := checkContext(t.ctx); err != nil {
					return nil, err
				}
			}
			if bFirst {
				dfs, ok := pIAFS.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("iafs decode failed")
				}
				FIRSTS += int64(dfs)
				CURS = FIRSTS
				bFirst = false
			} else {
				idsVal, ok := pIADS.Decode(arithDecoder)
				if !ok {
					break
				}
				dso := int32(t.SBDSOFFSET)
				if dso >= 16 {
					dso -= 32
				}
				CURS += int64(idsVal) + int64(dso)
			}
			if NINSTANCES >= t.SBNUMINSTANCES {
				break
			}
			CURT := int32(0)
			if t.SBSTRIPS != 1 && !(t.implicitRefinement && t.SBREFINE) {
				res, ok := pIAIT.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("iait decode failed")
				}
				CURT = res
			}
			TI := int32(STRIPT + int64(CURT))
			if t.implicitRefinement && t.SBREFINE {
				TI = 0
			}
			IDI, err := pIAID.Decode(arithDecoder)
			if err != nil {
				return nil, err
			}
			if IDI < 0 || uint32(IDI) >= t.SBNUMSYMS || uint64(IDI) >= uint64(len(t.SBSYMS)) {
				return nil, errors.New("idi out of bounds")
			}
			RI := int32(0)
			if t.SBREFINE {
				res, ok := pIARI.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("failed to decode refinement flag")
				}
				RI = res
			}
			var IBI *Image
			if RI == 0 {
				IBI = t.SBSYMS[IDI]
			} else {
				rdwi, ok := pIARDW.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("failed to decode refinement width")
				}
				rdhi, ok := pIARDH.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("failed to decode refinement height")
				}
				rdxi, ok := pIARDX.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("failed to decode refinement x")
				}
				rdyi, ok := pIARDY.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("failed to decode refinement y")
				}
				IBOI := t.SBSYMS[IDI]
				if IBOI != nil {
					WOI, okW := checkTRDDimension(uint32(IBOI.width), rdwi)
					HOI, okH := checkTRDDimension(uint32(IBOI.height), rdhi)
					refDX, okDX := checkTRDReferenceDimension(rdwi, 1, rdxi)
					refDY, okDY := checkTRDReferenceDimension(rdhi, 1, rdyi)
					if okW && okH && okDX && okDY {
						if WOI > JBig2MaxImageSize || HOI > JBig2MaxImageSize {
							return nil, errors.New("image size too large")
						}
						if _, err := t.budget.checkImage(int32(WOI), int32(HOI), false); err != nil {
							return nil, err
						}
						nextRef := reusePooledImage(refinementImage, int32(WOI), int32(HOI))
						if nextRef == nil {
							return nil, errors.New("failed to create image")
						}
						refinementImage = nextRef
						grrd.GRW = WOI
						grrd.GRH = HOI
						grrd.GRREFERENCE = IBOI
						grrd.GRREFERENCEDX = refDX
						grrd.GRREFERENCEDY = refDY
						IBI, err = grrd.decodeIntoClean(arithDecoder, grContexts, refinementImage)
						if err != nil {
							return nil, err
						}
					}
				}
			}
			if IBI != nil {
				WI := uint32(IBI.width)
				HI := uint32(IBI.height)
				if !t.TRANSPOSED && (t.REFCORNER == JBig2CornerTopRight || t.REFCORNER == JBig2CornerBottomRight) {
					CURS += int64(WI) - 1
				} else if t.TRANSPOSED && (t.REFCORNER == JBig2CornerBottomLeft || t.REFCORNER == JBig2CornerBottomRight) {
					CURS += int64(HI) - 1
				}
				SI := int32(CURS)
				compose := t.GetComposeData(SI, TI, WI, HI)
				IBI.ComposeTo(sbReg, compose.x, compose.y, t.SBCOMBOP)
				if t.colorImage != nil {
					if err := t.paintColorSymbol(IBI, compose.x, compose.y); err != nil {
						return nil, err
					}
				}
				if compose.increment > 0 {
					CURS += int64(compose.increment)
				}
			} else if t.colorImage != nil && len(t.colorRuns) > 0 {
				t.colorRuns[0].length--
				if t.colorRuns[0].length == 0 {
					t.colorRuns = t.colorRuns[1:]
				}
			}
			NINSTANCES++
		}
	}
	return sbReg, nil
}
