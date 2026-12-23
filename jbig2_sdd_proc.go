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
	"errors"
)

// SDDProc 符号字典的解码参数
type SDDProc struct {
	implicitRefinement bool
	SDHUFF             bool
	SDREFAGG           bool
	SDMMR              bool
	SDRTEMPLATE        bool
	SDTEMPLATE         uint8
	SDNUMINSYMS        uint32
	SDNUMNEWSYMS       uint32
	SDNUMEXSYMS        uint32
	SDINSYMS           []*Image
	SDHUFFDH           *HuffmanTable
	SDHUFFDW           *HuffmanTable
	SDHUFFBMSIZE       *HuffmanTable
	SDHUFFAGGINST      *HuffmanTable
	SDAT               [8]int8
	SDRAT              [4]int8
	ctx                context.Context
	budget             *decodeBudget
}

// NewSDDProc 创建符号字典解码器
// 返回: *SDDProc 符号字典解码器
func NewSDDProc() *SDDProc {
	return &SDDProc{}
}

// DecodeArith 使用算术编码解码符号字典
// 入参: arithDecoder 算术解码器, gbContexts 通用上下文, grContexts 细化上下文
// 返回: *SymbolDict 符号字典, error 错误信息
func (s *SDDProc) DecodeArith(arithDecoder *ArithDecoder, gbContexts, grContexts []ArithCtx) (*SymbolDict, error) {
	if err := checkContext(s.ctx); err != nil {
		return nil, err
	}
	if arithDecoder == nil || arithDecoder.IsComplete() {
		return nil, errors.New("arith decoder is complete")
	}
	defer arithDecoder.syncStream()
	intDec := acquireSDDArithIntDecoders()
	defer releaseSDDArithIntDecoders(intDec)
	SBSYMCODELENA := ceilLog2(s.SDNUMINSYMS + s.SDNUMNEWSYMS)
	if err := intDec.iaid.prepare(SBSYMCODELENA); err != nil {
		return nil, err
	}
	IADH := &intDec.iadh
	IADW := &intDec.iadw
	IAAI := &intDec.iaai
	IARDX := &intDec.iardx
	IARDY := &intDec.iardy
	IAEX := &intDec.iaex
	IAID := &intDec.iaid
	totalSyms := s.SDNUMINSYMS + s.SDNUMNEWSYMS
	var allSymsBuf [64]*Image
	var allSyms []*Image
	if totalSyms <= uint32(len(allSymsBuf)) {
		allSyms = allSymsBuf[:s.SDNUMINSYMS]
	} else {
		allSyms = make([]*Image, s.SDNUMINSYMS, totalSyms)
	}
	copy(allSyms, s.SDINSYMS)
	var arena imageArena
	arena.hint(s.SDNUMNEWSYMS)
	grd := GRDProc{
		GBTEMPLATE: s.SDTEMPLATE,
		ctx:        s.ctx,
		budget:     s.budget,
	}
	copy(grd.GBAT[:], s.SDAT[:])
	grrd := GRRDProc{
		GRTEMPLATE: s.SDRTEMPLATE,
		GRAT:       s.SDRAT,
		ctx:        s.ctx,
		budget:     s.budget,
	}
	trd := TRDProc{
		SBHUFF:      s.SDHUFF,
		SBREFINE:    true,
		SBSTRIPS:    1,
		SBCOMBOP:    ComposeOr,
		REFCORNER:   JBig2CornerTopLeft,
		SBRTEMPLATE: s.SDRTEMPLATE,
		SBRAT:       s.SDRAT,
		ctx:         s.ctx,
		budget:      s.budget,
	}
	ids := IntDecoderState{
		IADT: &intDec.iadt, IAFS: &intDec.iafs, IADS: &intDec.iads, IAIT: &intDec.iait,
		IARI: &intDec.iari, IARDW: &intDec.iardw, IARDH: &intDec.iardh, IARDX: IARDX, IARDY: IARDY,
		IAID: IAID,
	}
	HCHEIGHT := uint32(0)
	NSYMSDECODED := uint32(0)
	var symMem uint64
	for NSYMSDECODED < s.SDNUMNEWSYMS {
		if err := checkContext(s.ctx); err != nil {
			return nil, err
		}
		var BS *Image
		var err error
		HCDH, ok := IADH.Decode(arithDecoder)
		if !ok {
			return nil, errors.New("failed to decode hcdh")
		}
		HCHEIGHT = uint32(int32(HCHEIGHT) + HCDH)
		if HCHEIGHT > JBig2MaxImageSize {
			return nil, errors.New("image height too large")
		}
		SYMWIDTH := uint32(0)
		for {
			if NSYMSDECODED&63 == 0 {
				if err := checkContext(s.ctx); err != nil {
					return nil, err
				}
			}
			DW, ok := IADW.Decode(arithDecoder)
			if !ok {
				break
			}
			if NSYMSDECODED >= s.SDNUMNEWSYMS {
				return nil, errors.New("too many symbols decoded")
			}
			SYMWIDTH = uint32(int32(SYMWIDTH) + DW)
			if SYMWIDTH > JBig2MaxImageSize {
				return nil, errors.New("image width too large")
			}
			if HCHEIGHT == 0 || SYMWIDTH == 0 {
				allSyms = append(allSyms, nil)
				NSYMSDECODED++
				continue
			}
			BS = nil
			if !s.SDREFAGG {
				if _, err := s.budget.checkImage(int32(SYMWIDTH), int32(HCHEIGHT), false); err != nil {
					return nil, err
				}
				dst := arena.alloc(int32(SYMWIDTH), int32(HCHEIGHT))
				if dst == nil {
					return nil, errors.New("decoding error")
				}
				grd.GBW = SYMWIDTH
				grd.GBH = HCHEIGHT
				BS, err = grd.decodeArithClean(arithDecoder, gbContexts, dst)
				if err != nil {
					return nil, err
				}
			} else {
				REFAGGNINST, ok := IAAI.Decode(arithDecoder)
				if !ok {
					return nil, errors.New("failed to decode refaggninst")
				}
				if REFAGGNINST > 1 {
					if _, err := s.budget.checkImage(int32(SYMWIDTH), int32(HCHEIGHT), false); err != nil {
						return nil, err
					}
					dst := arena.alloc(int32(SYMWIDTH), int32(HCHEIGHT))
					if dst == nil {
						return nil, errors.New("failed to create text region image")
					}
					count := s.SDNUMINSYMS + NSYMSDECODED
					trd.SBW = SYMWIDTH
					trd.SBH = HCHEIGHT
					trd.SBNUMINSTANCES = uint32(REFAGGNINST)
					trd.SBNUMSYMS = count
					trd.SBSYMCODELEN = ceilLog2(count)
					trd.SBSYMS = allSyms[:count:count]
					BS, err = trd.decodeArithInto(arithDecoder, grContexts, &ids, dst)
					if err != nil {
						return nil, err
					}
				} else if REFAGGNINST == 1 {
					SBNUMSYMS := s.SDNUMINSYMS + NSYMSDECODED
					IDI, err := IAID.Decode(arithDecoder)
					if err != nil {
						return nil, err
					}
					if uint32(IDI) >= SBNUMSYMS {
						return nil, errors.New("idi out of bounds")
					}
					sbsyms_idi := allSyms[IDI]
					if sbsyms_idi == nil {
						return nil, errors.New("referenced symbol is nil")
					}
					RDXI, ok := IARDX.Decode(arithDecoder)
					if !ok {
						return nil, errors.New("failed to decode refinement x")
					}
					RDYI, ok := IARDY.Decode(arithDecoder)
					if !ok {
						return nil, errors.New("failed to decode refinement y")
					}
					if _, err := s.budget.checkImage(int32(SYMWIDTH), int32(HCHEIGHT), false); err != nil {
						return nil, err
					}
					dst := arena.alloc(int32(SYMWIDTH), int32(HCHEIGHT))
					if dst == nil {
						return nil, errors.New("failed to create image")
					}
					grrd.GRW = SYMWIDTH
					grrd.GRH = HCHEIGHT
					grrd.GRREFERENCE = sbsyms_idi
					grrd.GRREFERENCEDX = RDXI
					grrd.GRREFERENCEDY = RDYI
					if s.implicitRefinement && !s.SDRTEMPLATE {
						BS, err = grrd.decodeReferenceTemplate0Into(arithDecoder, grContexts, dst)
					} else {
						BS, err = grrd.decodeIntoClean(arithDecoder, grContexts, dst)
					}
					if err != nil {
						return nil, err
					}
				}
			}
			if BS != nil {
				symMem += uint64(len(BS.data))
				if err := s.budget.checkAddMemory(symMem); err != nil {
					return nil, err
				}
			}
			allSyms = append(allSyms, BS)
			NSYMSDECODED++
			if s.implicitRefinement && NSYMSDECODED == s.SDNUMNEWSYMS {
				break
			}
		}
	}
	SDNEWSYMS := allSyms[s.SDNUMINSYMS:]
	var exFlagsBuf [256]bool
	var EXFLAGS []bool
	if totalSyms <= uint32(len(exFlagsBuf)) {
		EXFLAGS = exFlagsBuf[:totalSyms]
	} else {
		EXFLAGS = make([]bool, totalSyms)
	}
	CUREXFLAG := false
	EXINDEX := uint32(0)
	num_ex_syms := uint32(0)
	implicit := false
	for EXINDEX < totalSyms {
		EXRUNLENGTH, ok := IAEX.Decode(arithDecoder)
		if !ok {
			return nil, errors.New("failed to decode exrunlength")
		}
		if EXINDEX == 0 && CUREXFLAG && EXRUNLENGTH == 0 && s.SDNUMEXSYMS == uint32(len(EXFLAGS)) {
			arithDecoder.syncStream()
			stream := arithDecoder.stream
			if stream.GetByteLeft() == 1 && stream.GetCurByte() == 0xff {
				for i := range EXFLAGS {
					EXFLAGS[i] = true
				}
				num_ex_syms = uint32(len(EXFLAGS))
				implicit = true
				break
			}
		}
		if EXRUNLENGTH < 0 || uint32(EXRUNLENGTH) > totalSyms-EXINDEX {
			return nil, errors.New("exrunlength out of bounds")
		}
		if CUREXFLAG {
			num_ex_syms += uint32(EXRUNLENGTH)
		}
		for i := uint32(0); i < uint32(EXRUNLENGTH); i++ {
			EXFLAGS[EXINDEX+i] = CUREXFLAG
		}
		EXINDEX += uint32(EXRUNLENGTH)
		CUREXFLAG = !CUREXFLAG
	}
	if num_ex_syms > s.SDNUMEXSYMS {
		return nil, errors.New("too many exported symbols")
	}
	return s.exportSymbols(SDNEWSYMS, EXFLAGS, num_ex_syms, implicit), nil
}

// exportSymbols 构建导出符号字典，直接共享只读输入符号位图指针
// 入参: symbols 新符号, flags 导出标志, count 导出数量, implicit 隐式引用标志
// 返回: *SymbolDict 符号字典
func (s *SDDProc) exportSymbols(symbols []*Image, flags []bool, count uint32, implicit bool) *SymbolDict {
	dict := NewSymbolDict()
	dict.implicitReferences = implicit
	if count != 0 {
		dict.Images = make([]*Image, 0, count)
	}
	for i := uint32(0); i < s.SDNUMINSYMS+s.SDNUMNEWSYMS; i++ {
		if !flags[i] {
			continue
		}
		if i < s.SDNUMINSYMS {
			dict.AddImage(s.SDINSYMS[i])
			dict.inheritedCount++
		} else {
			dict.AddImage(symbols[i-s.SDNUMINSYMS])
		}
	}
	return dict
}

// DecodeHuffman 使用霍夫曼编码解码符号字典
// 入参: stream 位流, gbContexts 通用上下文, grContexts 细化上下文
// 返回: *SymbolDict 符号字典, error 错误信息
func (s *SDDProc) DecodeHuffman(stream *BitStream, gbContexts, grContexts []ArithCtx) (*SymbolDict, error) {
	if err := checkContext(s.ctx); err != nil {
		return nil, err
	}
	huffmanDecoder := HuffmanDecoder{stream: stream}
	var subStream BitStream
	var arithDecoder ArithDecoder
	var arena imageArena
	arena.hint(s.SDNUMNEWSYMS)
	SBSYMCODELEN := max(uint32(ceilLog2(s.SDNUMINSYMS+s.SDNUMNEWSYMS)), 1)
	individualMMR := false
	var SDNEWSYMS []*Image
	var allSyms []*Image
	var SDNEWSYMWIDTHS []uint32
	var aggregateTables [8]*HuffmanTable
	var trd TRDProc
	var grrd GRRDProc
	grd := GRDProc{
		MMR:    true,
		ctx:    s.ctx,
		budget: s.budget,
	}
	if s.SDREFAGG {
		allSyms = make([]*Image, s.SDNUMINSYMS, s.SDNUMINSYMS+s.SDNUMNEWSYMS)
		copy(allSyms, s.SDINSYMS)
		aggregateTables = [8]*HuffmanTable{
			standardTable(6), standardTable(8), standardTable(11),
			standardTable(15), standardTable(15), standardTable(15),
			standardTable(15), standardTable(1),
		}
		trd = TRDProc{
			SBHUFF:          s.SDHUFF,
			SBREFINE:        true,
			SBSTRIPS:        1,
			SBCOMBOP:        ComposeOr,
			REFCORNER:       JBig2CornerTopLeft,
			SBHUFFFS:        aggregateTables[0],
			SBHUFFDS:        aggregateTables[1],
			SBHUFFDT:        aggregateTables[2],
			SBHUFFRDW:       aggregateTables[3],
			SBHUFFRDH:       aggregateTables[4],
			SBHUFFRDX:       aggregateTables[5],
			SBHUFFRDY:       aggregateTables[6],
			SBHUFFRSIZE:     aggregateTables[7],
			SBRTEMPLATE:     s.SDRTEMPLATE,
			SBRAT:           s.SDRAT,
			fixedSymCodeLen: uint8(SBSYMCODELEN),
			ctx:             s.ctx,
			budget:          s.budget,
		}
		grrd = GRRDProc{
			GRTEMPLATE: s.SDRTEMPLATE,
			GRAT:       s.SDRAT,
			ctx:        s.ctx,
			budget:     s.budget,
		}
	} else {
		SDNEWSYMS = make([]*Image, s.SDNUMNEWSYMS)
		SDNEWSYMWIDTHS = make([]uint32, s.SDNUMNEWSYMS)
	}
	HCHEIGHT := uint32(0)
	NSYMSDECODED := uint32(0)
	var symMem uint64
	var pooledBHC *Image
	defer func() { releasePooledImage(pooledBHC) }()
	for NSYMSDECODED < s.SDNUMNEWSYMS {
		if err := checkContext(s.ctx); err != nil {
			return nil, err
		}
		var HCDH int32
		if res := huffmanDecoder.DecodeAValue(s.SDHUFFDH, &HCDH); res != 0 {
			return nil, errors.New("failed to decode hcdh")
		}
		HCHEIGHT = uint32(int32(HCHEIGHT) + HCDH)
		if HCHEIGHT > JBig2MaxImageSize {
			return nil, errors.New("image height too large")
		}
		SYMWIDTH := uint32(0)
		TOTWIDTH := uint32(0)
		HCFIRSTSYM := NSYMSDECODED
		for {
			if NSYMSDECODED&63 == 0 {
				if err := checkContext(s.ctx); err != nil {
					return nil, err
				}
			}
			var DW int32
			res := huffmanDecoder.DecodeAValue(s.SDHUFFDW, &DW)
			if res == JBig2OOB {
				break
			}
			if res != 0 {
				return nil, errors.New("failed to decode dw")
			}
			if NSYMSDECODED >= s.SDNUMNEWSYMS {
				return nil, errors.New("too many symbols decoded")
			}
			SYMWIDTH = uint32(int32(SYMWIDTH) + DW)
			if SYMWIDTH > JBig2MaxImageSize {
				return nil, errors.New("image width too large")
			}
			if !s.SDREFAGG {
				if TOTWIDTH > 2147483647-SYMWIDTH {
					return nil, errors.New("total width too large")
				}
				TOTWIDTH += SYMWIDTH
			}
			if HCHEIGHT == 0 || SYMWIDTH == 0 {
				if s.SDREFAGG {
					allSyms = append(allSyms, nil)
				}
				NSYMSDECODED++
				continue
			}
			var BS *Image
			if s.SDREFAGG {
				var REFAGGNINST int32
				if huffmanDecoder.DecodeAValue(s.SDHUFFAGGINST, &REFAGGNINST) != 0 {
					return nil, errors.New("failed to decode refaggninst")
				}
				if REFAGGNINST > 1 {
					if _, err := s.budget.checkImage(int32(SYMWIDTH), int32(HCHEIGHT), false); err != nil {
						return nil, err
					}
					dst := arena.alloc(int32(SYMWIDTH), int32(HCHEIGHT))
					if dst == nil {
						return nil, errors.New("failed to create text region image")
					}
					count := s.SDNUMINSYMS + NSYMSDECODED
					trd.SBW = SYMWIDTH
					trd.SBH = HCHEIGHT
					trd.SBNUMINSTANCES = uint32(REFAGGNINST)
					trd.SBNUMSYMS = count
					trd.SBSYMS = allSyms[:count:count]
					var err error
					BS, err = trd.decodeHuffmanInto(stream, grContexts, dst)
					if err != nil {
						return nil, err
					}
				} else if REFAGGNINST == 1 {
					SBNUMSYMS := s.SDNUMINSYMS + NSYMSDECODED
					IDI, err := stream.ReadNBits(SBSYMCODELEN)
					if err != nil {
						return nil, err
					}
					if IDI >= SBNUMSYMS {
						return nil, errors.New("idi out of bounds")
					}
					sbsyms_idi := allSyms[IDI]
					if sbsyms_idi == nil {
						return nil, errors.New("referenced symbol is nil")
					}
					var RDXI, RDYI, nVal int32
					if huffmanDecoder.DecodeAValue(aggregateTables[3], &RDXI) != 0 ||
						huffmanDecoder.DecodeAValue(aggregateTables[3], &RDYI) != 0 ||
						huffmanDecoder.DecodeAValue(aggregateTables[7], &nVal) != 0 {
						return nil, errors.New("failed to decode refinement values")
					}
					stream.AlignByte()
					if nVal < 0 || uint64(nVal) > uint64(stream.GetByteLeft()) {
						return nil, errors.New("invalid refinement size")
					}
					if _, err := s.budget.checkImage(int32(SYMWIDTH), int32(HCHEIGHT), false); err != nil {
						return nil, err
					}
					dst := arena.alloc(int32(SYMWIDTH), int32(HCHEIGHT))
					if dst == nil {
						return nil, errors.New("failed to create image")
					}
					grrd.GRW = SYMWIDTH
					grrd.GRH = HCHEIGHT
					grrd.GRREFERENCE = sbsyms_idi
					grrd.GRREFERENCEDX = RDXI
					grrd.GRREFERENCEDY = RDYI
					subStream.reset(stream.GetPointer()[:nVal], stream.GetKey(), stream.littleEndian)
					arithDecoder.reset(&subStream)
					BS, err = grrd.decodeIntoClean(&arithDecoder, grContexts, dst)
					if err != nil {
						return nil, err
					}
					stream.AddOffset(uint32(nVal))
				}
				if BS != nil {
					symMem += uint64(len(BS.data))
					if err := s.budget.checkAddMemory(symMem); err != nil {
						return nil, err
					}
				}
				allSyms = append(allSyms, BS)
			}
			if !s.SDREFAGG {
				SDNEWSYMWIDTHS[NSYMSDECODED] = SYMWIDTH
			}
			NSYMSDECODED++
		}
		if !s.SDREFAGG {
			var BMSIZE int32
			if huffmanDecoder.DecodeAValue(s.SDHUFFBMSIZE, &BMSIZE) != 0 {
				return nil, errors.New("failed to decode bmsize")
			}
			stream.AlignByte()
			var BHC *Image
			if BMSIZE == 0 {
				if _, err := s.budget.checkImage(int32(TOTWIDTH), int32(HCHEIGHT), false); err != nil {
					return nil, err
				}
				stride := (TOTWIDTH + 7) / 8
				if stream.GetByteLeft() < stride*HCHEIGHT {
					return nil, errors.New("insufficient data for grid")
				}
				nextBHC := reusePooledImage(pooledBHC, int32(TOTWIDTH), int32(HCHEIGHT))
				if nextBHC == nil {
					return nil, errors.New("failed to create grid image")
				}
				pooledBHC = nextBHC
				BHC = pooledBHC
				dataSize := stride * HCHEIGHT
				copy(BHC.Data(), stream.GetPointer()[:dataSize])
				stream.AddOffset(dataSize)
			} else {
				if BMSIZE < 0 || stream.GetByteLeft() < uint32(BMSIZE) {
					return nil, errors.New("insufficient data for mmr")
				}
				mmrData := stream.GetPointer()[:BMSIZE]
				mmrStart := stream.GetOffset()
				stream.AddOffset(uint32(BMSIZE))
				subStream.reset(mmrData, 0, false)
				var mmrFailed bool
				var mmrErr error
				if _, err := s.budget.checkImage(int32(TOTWIDTH), int32(HCHEIGHT), false); err != nil {
					return nil, err
				}
				nextBHC := reusePooledImage(pooledBHC, int32(TOTWIDTH), int32(HCHEIGHT))
				if nextBHC == nil {
					mmrFailed = true
				} else {
					pooledBHC = nextBHC
					BHC = pooledBHC
					if TOTWIDTH > JBig2MaxImageSize {
						mmrDec := NewMMRDecompressor(int(TOTWIDTH), int(HCHEIGHT), &subStream)
						mmrDec.ctx = s.ctx
						mmrDec.budget = s.budget
						mmrErr = mmrDec.uncompressInto(BHC, false)
						mmrFailed = mmrErr != nil
					} else {
						grd.GBW = TOTWIDTH
						grd.GBH = HCHEIGHT
						mmrFailed = grd.decodeMMRClean(BHC, &subStream) == JBig2SegmentError
						mmrErr = grd.err
					}
				}
				if mmrFailed || BHC == nil {
					if mmrErr != nil && (errors.Is(mmrErr, ErrLimitExceeded) || checkContext(s.ctx) != nil) {
						return nil, mmrErr
					}
					if BMSIZE != 1 {
						return nil, errors.New("mmr decoding failure")
					}
					stream.SetOffset(mmrStart)
					for i := HCFIRSTSYM; i < NSYMSDECODED; i++ {
						w := int32(SDNEWSYMWIDTHS[i])
						h := int32(HCHEIGHT)
						if _, err := s.budget.checkImage(w, h, false); err != nil {
							return nil, err
						}
						sub := arena.alloc(w, h)
						if sub == nil {
							return nil, errors.New("failed to create image")
						}
						mmrDec := NewMMRDecompressor(int(SDNEWSYMWIDTHS[i]), int(HCHEIGHT), stream)
						mmrDec.ctx = s.ctx
						mmrDec.budget = s.budget
						if err := mmrDec.uncompressInto(sub, false); err != nil {
							return nil, err
						}
						SDNEWSYMS[i] = sub
						symMem += uint64(len(sub.data))
						if err := s.budget.checkAddMemory(symMem); err != nil {
							return nil, err
						}
					}
					individualMMR = true
					continue
				}
			}
			if BHC != nil {
				nTmp := uint32(0)
				currentSym := HCFIRSTSYM
				for i := uint32(0); i < NSYMSDECODED-HCFIRSTSYM; i++ {
					idx := currentSym + i
					w := int32(SDNEWSYMWIDTHS[idx])
					h := int32(HCHEIGHT)
					var sub *Image
					if w > 0 && h > 0 {
						sub = arena.alloc(w, h)
						if sub != nil {
							BHC.ComposeTo(sub, -int32(nTmp), 0, ComposeReplace)
						}
					}
					SDNEWSYMS[idx] = sub
					if sub != nil {
						symMem += uint64(len(sub.data))
						if err := s.budget.checkAddMemory(symMem); err != nil {
							return nil, err
						}
					}
					nTmp += SDNEWSYMWIDTHS[idx]
				}
			}
		}
	}
	if s.SDREFAGG {
		SDNEWSYMS = allSyms[s.SDNUMINSYMS:]
	}
	totalSyms := s.SDNUMINSYMS + s.SDNUMNEWSYMS
	var exFlagsBuf [256]bool
	var EXFLAGS []bool
	if totalSyms <= uint32(len(exFlagsBuf)) {
		EXFLAGS = exFlagsBuf[:totalSyms]
	} else {
		EXFLAGS = make([]bool, totalSyms)
	}
	CUREXFLAG := false
	EXINDEX := uint32(0)
	num_ex_syms := uint32(0)
	pTable := standardTable(1)
	implicit := false
	for EXINDEX < s.SDNUMINSYMS+s.SDNUMNEWSYMS {
		var EXRUNLENGTH int32
		if res := huffmanDecoder.DecodeAValue(pTable, &EXRUNLENGTH); res != 0 {
			return nil, errors.New("failed to decode exrunlength")
		}
		if individualMMR && EXINDEX == 0 && CUREXFLAG && EXRUNLENGTH == 0 && s.SDNUMEXSYMS == uint32(len(EXFLAGS)) &&
			stream.GetByteLeft() == 1 && stream.GetCurByte()&byte((1<<(8-stream.bitIdx))-1) == 0 {
			for i := range EXFLAGS {
				EXFLAGS[i] = true
			}
			num_ex_syms = uint32(len(EXFLAGS))
			implicit = true
			break
		}
		if EXRUNLENGTH < 0 || uint32(EXRUNLENGTH) > s.SDNUMINSYMS+s.SDNUMNEWSYMS-EXINDEX {
			return nil, errors.New("exrunlength out of bounds")
		}
		if CUREXFLAG {
			num_ex_syms += uint32(EXRUNLENGTH)
		}
		for i := uint32(0); i < uint32(EXRUNLENGTH); i++ {
			EXFLAGS[EXINDEX+i] = CUREXFLAG
		}
		EXINDEX += uint32(EXRUNLENGTH)
		CUREXFLAG = !CUREXFLAG
	}
	if num_ex_syms > s.SDNUMEXSYMS {
		return nil, errors.New("too many exported symbols")
	}
	return s.exportSymbols(SDNEWSYMS, EXFLAGS, num_ex_syms, implicit), nil
}
