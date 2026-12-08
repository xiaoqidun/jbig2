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

// 通用区域模板的典型预测上下文索引、位移和像素掩码
var (
	kOptConstant1  = []uint16{0x9b25, 0x0795, 0x00e5}
	kOptConstant9  = []uint{0x000c, 0x0009, 0x0007}
	kOptConstant10 = []uint32{0x0007, 0x000f, 0x0007}
	kOptConstant11 = []uint32{0x001f, 0x001f, 0x000f}
	kOptConstant12 = []uint32{0x000f, 0x0007, 0x0003}
)

// decodeTemplate0Opt3 使用固定自适应像素位置解码模板0
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate0Opt3(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[0x9b25]) != 0 {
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
		line1 := getPixelFromRow(row2, 2, img.width)
		line1 |= getPixelFromRow(row2, 1, img.width) << 1
		line1 |= getPixelFromRow(row2, 0, img.width) << 2
		line2 := getPixelFromRow(row1, 2, img.width)
		line2 |= getPixelFromRow(row1, 1, img.width) << 1
		line2 |= getPixelFromRow(row1, 0, img.width) << 2
		context := line2<<5 | line1<<11
		interiorEnd := min(int32(g.GBW), img.width-3) &^ 7
		if row1 == nil || row2 == nil || hasSkip {
			interiorEnd = 0
		}
		w := int32(0)
		for w < interiorEnd {
			index := w >> 3
			window1 := (uint16(row1[index])<<8 | uint16(row1[index+1])) << 3
			window2 := (uint16(row2[index])<<8 | uint16(row2[index+1])) << 3
			var outByte byte
			for range 8 {
				context |= uint32(window1>>15) << 4
				bVal := decoder.Decode(&gbContexts[context])
				outByte = (outByte << 1) | byte(bVal)
				context = (context<<1)&0xf7ee | uint32(window2>>15)<<11 | uint32(bVal)
				window1 <<= 1
				window2 <<= 1
			}
			row[index] = outByte
			w += 8
		}
		for ; w < int32(g.GBW); w++ {
			bVal := 0
			row1Next := getPixelFromRow(row1, w+3, img.width)
			row2Next := getPixelFromRow(row2, w+3, img.width)
			context |= row1Next << 4
			if !hasSkip || g.SKIP.GetPixel(w, h) == 0 {
				if complete {
					return JBig2SegmentError
				}
				bVal = decoder.Decode(&gbContexts[context])
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0xf7ee | row2Next<<11 | uint32(bVal)
		}
	}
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
	var at [24]int8
	copy(at[:8], g.GBAT[:])
	copy(at[8:], g.GBATEXT[:])
	shifts := [12]uint{1, 13, 9, 14, 12, 5, 2, 3, 11, 4, 15, 10}
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[0x9b25]) != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		for w := int32(0); w < int32(g.GBW); w++ {
			if hasSkip && g.SKIP.GetPixel(w, h) != 0 {
				continue
			}
			if complete {
				return JBig2SegmentError
			}
			context := uint32(img.GetPixel(w-1, h))
			context |= uint32(img.GetPixel(w+1, h-1)) << 6
			context |= uint32(img.GetPixel(w, h-1)) << 7
			context |= uint32(img.GetPixel(w-1, h-1)) << 8
			for i, shift := range shifts {
				context |= uint32(img.GetPixel(w+int32(at[2*i]), h+int32(at[2*i+1]))) << shift
			}
			if decoder.Decode(&gbContexts[context]) != 0 {
				img.SetPixel(w, h, 1)
			}
		}
	}
	return JBig2SegmentParseComplete
}

// decodeTemplate0Unopt 按指定的自适应像素位置解码模板0
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate0Unopt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	return g.decodeTemplateUnopt(state, 0)
}

// decodeTemplate1Opt3 使用固定自适应像素位置解码模板1
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate1Opt3(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[0x0795]) != 0 {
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
		line1 := getPixelFromRow(row2, 2, img.width)
		line1 |= getPixelFromRow(row2, 1, img.width) << 1
		line1 |= getPixelFromRow(row2, 0, img.width) << 2
		line2 := getPixelFromRow(row1, 2, img.width)
		line2 |= getPixelFromRow(row1, 1, img.width) << 1
		line2 |= getPixelFromRow(row1, 0, img.width) << 2
		context := line2<<4 | line1<<9
		interiorEnd := min(int32(g.GBW), img.width-3) &^ 7
		if row1 == nil || row2 == nil || hasSkip {
			interiorEnd = 0
		}
		w := int32(0)
		for w < interiorEnd {
			index := w >> 3
			window1 := (uint16(row1[index])<<8 | uint16(row1[index+1])) << 3
			window2 := (uint16(row2[index])<<8 | uint16(row2[index+1])) << 3
			var outByte byte
			for range 8 {
				context |= uint32(window1>>15) << 3
				bVal := decoder.Decode(&gbContexts[context])
				outByte = (outByte << 1) | byte(bVal)
				context = (context<<1)&0x1df6 | uint32(window2>>15)<<9 | uint32(bVal)
				window1 <<= 1
				window2 <<= 1
			}
			row[index] = outByte
			w += 8
		}
		for ; w < int32(g.GBW); w++ {
			bVal := 0
			context |= getPixelFromRow(row1, w+3, img.width) << 3
			if !hasSkip || g.SKIP.GetPixel(w, h) == 0 {
				if complete {
					return JBig2SegmentError
				}
				bVal = decoder.Decode(&gbContexts[context])
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0x1df6 | getPixelFromRow(row2, w+3, img.width)<<9 | uint32(bVal)
		}
	}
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
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[0x00e5]) != 0 {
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
		line1 := getPixelFromRow(row2, 1, img.width)
		line1 |= getPixelFromRow(row2, 0, img.width) << 1
		line2 := getPixelFromRow(row1, 1, img.width)
		line2 |= getPixelFromRow(row1, 0, img.width) << 1
		context := line2<<3 | line1<<7
		interiorEnd := min(int32(g.GBW), img.width-2) &^ 7
		if row1 == nil || row2 == nil || hasSkip {
			interiorEnd = 0
		}
		w := int32(0)
		for w < interiorEnd {
			index := w >> 3
			window1 := (uint16(row1[index])<<8 | uint16(row1[index+1])) << 2
			window2 := (uint16(row2[index])<<8 | uint16(row2[index+1])) << 2
			var outByte byte
			for range 8 {
				context |= uint32(window1>>15) << 2
				bVal := decoder.Decode(&gbContexts[context])
				outByte = (outByte << 1) | byte(bVal)
				context = (context<<1)&0x037a | uint32(window2>>15)<<7 | uint32(bVal)
				window1 <<= 1
				window2 <<= 1
			}
			row[index] = outByte
			w += 8
		}
		for ; w < int32(g.GBW); w++ {
			bVal := 0
			context |= getPixelFromRow(row1, w+2, img.width) << 2
			if !hasSkip || g.SKIP.GetPixel(w, h) == 0 {
				if complete {
					return JBig2SegmentError
				}
				bVal = decoder.Decode(&gbContexts[context])
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0x037a | getPixelFromRow(row2, w+2, img.width)<<7 | uint32(bVal)
		}
	}
	return JBig2SegmentParseComplete
}

// decodeTemplate3Opt 通过字节滑窗和滚动上下文解码固定位置的模板3
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplate3Opt(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[0x0195]) != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		previousRow := img.row(h - 1)
		row := img.row(h)
		context := getPixelFromRow(previousRow, 1, img.width) << 5
		context |= getPixelFromRow(previousRow, 0, img.width) << 6
		interiorEnd := min(int32(g.GBW), img.width-2) &^ 7
		if previousRow == nil || hasSkip {
			interiorEnd = 0
		}
		w := int32(0)
		for w < interiorEnd {
			index := w >> 3
			window1 := (uint16(previousRow[index])<<8 | uint16(previousRow[index+1])) << 2
			var outByte byte
			for range 8 {
				context |= uint32(window1>>15) << 4
				bVal := decoder.Decode(&gbContexts[context])
				outByte = (outByte << 1) | byte(bVal)
				context = (context<<1)&0x03ee | uint32(bVal)
				window1 <<= 1
			}
			row[index] = outByte
			w += 8
		}
		for ; w < int32(g.GBW); w++ {
			bVal := 0
			context |= getPixelFromRow(previousRow, w+2, img.width) << 4
			if !hasSkip || g.SKIP.GetPixel(w, h) == 0 {
				if complete {
					return JBig2SegmentError
				}
				bVal = decoder.Decode(&gbContexts[context])
			}
			if bVal != 0 {
				setPixelInRow(row, w)
			}
			context = (context<<1)&0x03ee | uint32(bVal)
		}
	}
	return JBig2SegmentParseComplete
}

// decodeTemplateUnopt 按模板及自适应像素位置逐像素解码
// 入参: state 解码状态, opt 模板编号
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeTemplateUnopt(state *ProgressiveArithDecodeState, opt int) JBig2SegmentState {
	img := *state.Image
	gbContexts := state.GbContexts
	decoder := state.ArithDecoder
	hasSkip := g.USESKIP && g.SKIP != nil
	complete := decoder.IsComplete()
	if g.loopIndex < g.GBH && complete && (g.TPGDON || (g.GBW > 0 && !hasSkip)) {
		return JBig2SegmentError
	}
	mod2 := int32(opt % 2)
	div2 := int32(opt / 2)
	shift := uint(4 - opt)
	shiftC9 := kOptConstant9[opt]
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[kOptConstant1[opt]]) != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		line1 := uint32(img.GetPixel(1+mod2, h-2))
		line1 |= uint32(img.GetPixel(mod2, h-2)) << 1
		if opt == 1 {
			line1 |= uint32(img.GetPixel(0, h-2)) << 2
		}
		line2 := uint32(img.GetPixel(2-div2, h-1))
		line2 |= uint32(img.GetPixel(1-div2, h-1)) << 1
		if opt < 2 {
			line2 |= uint32(img.GetPixel(0, h-1)) << 2
		}
		line3 := uint32(0)
		for w := int32(0); w < int32(g.GBW); w++ {
			bVal := 0
			if !hasSkip || g.SKIP.GetPixel(w, h) == 0 {
				if complete {
					return JBig2SegmentError
				}
				CONTEXT := line3
				CONTEXT |= uint32(img.GetPixel(w+int32(g.GBAT[0]), h+int32(g.GBAT[1]))) << shift
				CONTEXT |= line2 << (shift + 1)
				CONTEXT |= line1 << shiftC9
				if opt == 0 {
					CONTEXT |= uint32(img.GetPixel(w+int32(g.GBAT[2]), h+int32(g.GBAT[3]))) << 10
					CONTEXT |= uint32(img.GetPixel(w+int32(g.GBAT[4]), h+int32(g.GBAT[5]))) << 11
					CONTEXT |= uint32(img.GetPixel(w+int32(g.GBAT[6]), h+int32(g.GBAT[7]))) << 15
				}
				bVal = decoder.Decode(&gbContexts[CONTEXT])
			}
			if bVal != 0 {
				img.SetPixel(w, h, bVal)
			}
			line1 = ((line1 << 1) | uint32(img.GetPixel(w+2+mod2, h-2))) & kOptConstant10[opt]
			line2 = ((line2 << 1) | uint32(img.GetPixel(w+3-div2, h-1))) & kOptConstant11[opt]
			line3 = ((line3 << 1) | uint32(bVal)) & kOptConstant12[opt]
		}
	}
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
	for ; g.loopIndex < g.GBH; g.loopIndex++ {
		if g.loopIndex&63 == 0 {
			if err := checkContext(g.ctx); err != nil {
				g.err = err
				return JBig2SegmentError
			}
		}
		h := int32(g.loopIndex)
		if g.TPGDON {
			if decoder.Decode(&gbContexts[0x0195]) != 0 {
				g.ltp ^= 1
			}
		}
		if g.ltp == 1 {
			img.CopyLine(h, h-1)
			continue
		}
		line1 := uint32(img.GetPixel(1, h-1))
		line1 |= uint32(img.GetPixel(0, h-1)) << 1
		line2 := uint32(0)
		for w := int32(0); w < int32(g.GBW); w++ {
			bVal := 0
			if !hasSkip || g.SKIP.GetPixel(w, h) == 0 {
				if complete {
					return JBig2SegmentError
				}
				CONTEXT := line2
				CONTEXT |= uint32(img.GetPixel(w+int32(g.GBAT[0]), h+int32(g.GBAT[1]))) << 4
				CONTEXT |= line1 << 5
				bVal = decoder.Decode(&gbContexts[CONTEXT])
			}
			if bVal != 0 {
				img.SetPixel(w, h, bVal)
			}
			line1 = ((line1 << 1) | uint32(img.GetPixel(w+2, h-1))) & 0x1f
			line2 = ((line2 << 1) | uint32(bVal)) & 0x0f
		}
	}
	return JBig2SegmentParseComplete
}
