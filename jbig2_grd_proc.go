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
)

// GRDProc 通用区域的解码参数与状态
type GRDProc struct {
	MMR         bool
	GBW         uint32
	GBH         uint32
	GBTEMPLATE  uint8
	TPGDON      bool
	EXTTEMPLATE bool
	USESKIP     bool
	SKIP        *Image
	GBAT        [8]int32
	GBATEXT     [16]int32
	loopIndex   uint32
	decodeType  uint16
	ltp         int
	replaceRect Rect
	ctx         context.Context
	budget      *decodeBudget
	err         error
}

// ProgressiveArithDecodeState 渐进式算术解码状态
// Image接收解码图像，GbContexts按GetHuffContextSize分配并随解码更新
type ProgressiveArithDecodeState struct {
	Image        **Image
	ArithDecoder *ArithDecoder
	GbContexts   []ArithCtx
}

// NewGRDProc 创建通用区域解码器
// 返回: *GRDProc 通用区域解码器
func NewGRDProc() *GRDProc {
	return &GRDProc{}
}

// StartDecodeArith 初始化图像并开始通用区域的算术解码
// 图像尺寸与GBW和GBH一致时清空复用，否则创建新图像
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) StartDecodeArith(state *ProgressiveArithDecodeState) JBig2SegmentState {
	g.err = nil
	if err := checkContext(g.ctx); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	if g.GBW > JBig2MaxImageSize || g.GBH > JBig2MaxImageSize {
		return JBig2SegmentError
	}
	created := *state.Image == nil || (*state.Image).Width() != int32(g.GBW) || (*state.Image).Height() != int32(g.GBH)
	if created {
		if _, err := g.budget.checkImage(int32(g.GBW), int32(g.GBH), false); err != nil {
			g.err = err
			return JBig2SegmentError
		}
		*state.Image = NewImage(int32(g.GBW), int32(g.GBH))
	}
	if *state.Image == nil {
		return JBig2SegmentError
	}
	if !created {
		(*state.Image).Fill(false)
	}
	g.decodeType = 1
	g.ltp = 0
	g.loopIndex = 0
	return g.ProgressiveDecodeArith(state)
}

// StartDecodeMMR 初始化图像并解码MMR通用区域
// 入参: image 图像指针, stream 位流
// 返回: JBig2SegmentState 状态
func (g *GRDProc) StartDecodeMMR(image **Image, stream *BitStream) JBig2SegmentState {
	g.err = nil
	if err := checkContext(g.ctx); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	if g.GBW > JBig2MaxImageSize || g.GBH > JBig2MaxImageSize {
		return JBig2SegmentError
	}
	if _, err := g.budget.checkImage(int32(g.GBW), int32(g.GBH), false); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	*image = NewImage(int32(g.GBW), int32(g.GBH))
	if *image == nil {
		return JBig2SegmentError
	}
	if err := decodeG4Context(g.ctx, g.budget, stream, *image, false); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	g.replaceRect = Rect{0, 0, (*image).Width(), (*image).Height()}
	return JBig2SegmentParseComplete
}

// decodeMMRClean 将MMR通用区域直接解码到已清零且尺寸匹配的目标位图
// 入参: image 已清零的目标位图, stream 位流
// 返回: JBig2SegmentState 状态
func (g *GRDProc) decodeMMRClean(image *Image, stream *BitStream) JBig2SegmentState {
	g.err = nil
	if err := checkContext(g.ctx); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	if image == nil || g.GBW > JBig2MaxImageSize || g.GBH > JBig2MaxImageSize ||
		image.Width() != int32(g.GBW) || image.Height() != int32(g.GBH) {
		return JBig2SegmentError
	}
	if err := decodeG4Context(g.ctx, g.budget, stream, image, false); err != nil {
		g.err = err
		return JBig2SegmentError
	}
	g.replaceRect = Rect{0, 0, image.Width(), image.Height()}
	return JBig2SegmentParseComplete
}

// ContinueDecode 从当前行继续通用区域解码
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) ContinueDecode(state *ProgressiveArithDecodeState) JBig2SegmentState {
	if g.decodeType != 1 {
		return JBig2SegmentError
	}
	return g.ProgressiveDecodeArith(state)
}

// DecodeArith 使用算术编码解码通用区域
// contexts按GetHuffContextSize分配，解码过程中更新上下文
// 入参: decoder 解码器, contexts 上下文
// 返回: *Image 图像, error 错误信息
func (g *GRDProc) DecodeArith(decoder *ArithDecoder, contexts []ArithCtx) (*Image, error) {
	return g.decodeArithInto(decoder, contexts, nil)
}

// decodeArithInto 解码通用区域，尺寸一致时复用目标位图
// 入参: decoder 算术解码器, contexts 上下文, img 可复用的目标位图
// 返回: *Image 图像, error 错误信息
func (g *GRDProc) decodeArithInto(decoder *ArithDecoder, contexts []ArithCtx, img *Image) (*Image, error) {
	state := ProgressiveArithDecodeState{
		Image:        &img,
		ArithDecoder: decoder,
		GbContexts:   contexts,
	}
	res := g.StartDecodeArith(&state)
	if res == JBig2SegmentError {
		if g.err != nil {
			return nil, g.err
		}
		return nil, errors.New("decoding error")
	}
	return *state.Image, nil
}

// decodeArithClean 将通用区域直接解码到已清零且尺寸匹配的目标位图
// 入参: decoder 算术解码器, contexts 上下文, img 已清零的目标位图
// 返回: *Image 图像, error 错误信息
func (g *GRDProc) decodeArithClean(decoder *ArithDecoder, contexts []ArithCtx, img *Image) (*Image, error) {
	g.err = nil
	if err := checkContext(g.ctx); err != nil {
		g.err = err
		return nil, err
	}
	if img == nil || g.GBW > JBig2MaxImageSize || g.GBH > JBig2MaxImageSize ||
		img.Width() != int32(g.GBW) || img.Height() != int32(g.GBH) {
		return nil, errors.New("decoding error")
	}
	g.decodeType = 1
	g.ltp = 0
	g.loopIndex = 0
	state := ProgressiveArithDecodeState{
		Image:        &img,
		ArithDecoder: decoder,
		GbContexts:   contexts,
	}
	res := g.ProgressiveDecodeArith(&state)
	if res == JBig2SegmentError {
		if g.err != nil {
			return nil, g.err
		}
		return nil, errors.New("decoding error")
	}
	return img, nil
}

// GetReplaceRect 获取替换区域
// 返回本次解码更新的矩形，右边界和下边界不包含在区域内
// 返回: Rect 区域
func (g *GRDProc) GetReplaceRect() Rect {
	return g.replaceRect
}

// ProgressiveDecodeArith 按模板解码剩余行并记录本次更新区域
// 入参: state 解码状态
// 返回: JBig2SegmentState 状态
func (g *GRDProc) ProgressiveDecodeArith(state *ProgressiveArithDecodeState) JBig2SegmentState {
	img := *state.Image
	g.replaceRect = Rect{0, int32(g.loopIndex), img.Width(), int32(g.loopIndex)}
	var res JBig2SegmentState
	switch g.GBTEMPLATE {
	case 0:
		if g.EXTTEMPLATE {
			res = g.decodeTemplate0Extended(state)
		} else if g.useTemplate0Opt3() {
			res = g.decodeTemplate0Opt3(state)
		} else {
			res = g.decodeTemplate0Unopt(state)
		}
	case 1:
		if g.useTemplate1Opt3() {
			res = g.decodeTemplate1Opt3(state)
		} else {
			res = g.decodeTemplate1Unopt(state)
		}
	case 2:
		if g.useTemplate23Opt3() {
			res = g.decodeTemplate2Opt(state)
		} else {
			res = g.decodeTemplateUnopt(state, 2)
		}
	default:
		if g.useTemplate23Opt3() {
			res = g.decodeTemplate3Opt(state)
		} else {
			res = g.decodeTemplate3Unopt(state)
		}
	}
	g.replaceRect.Bottom = int32(g.loopIndex)
	if res == JBig2SegmentParseComplete {
		g.loopIndex = 0
	}
	state.ArithDecoder.syncStream()
	return res
}

// useTemplate0Opt3 检查模板0的自适应像素是否位于固定优化位置
// 返回: bool 是否可用
func (g *GRDProc) useTemplate0Opt3() bool {
	return g.GBAT[0] == 3 && g.GBAT[1] == -1 && g.GBAT[2] == -3 &&
		g.GBAT[3] == -1 && g.GBAT[4] == 2 && g.GBAT[5] == -2 &&
		g.GBAT[6] == -2 && g.GBAT[7] == -2
}

// useTemplate1Opt3 检查模板1的自适应像素是否位于固定优化位置
// 返回: bool 是否可用
func (g *GRDProc) useTemplate1Opt3() bool {
	return g.GBAT[0] == 3 && g.GBAT[1] == -1
}

// useTemplate23Opt3 检查模板2或3的自适应像素是否位于固定优化位置
// 返回: bool 是否可用
func (g *GRDProc) useTemplate23Opt3() bool {
	return g.GBAT[0] == 2 && g.GBAT[1] == -1
}
