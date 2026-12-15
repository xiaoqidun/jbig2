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

// PDDProc 模式字典的解码参数
type PDDProc struct {
	HDMMR      bool
	HDPW, HDPH uint8
	GRAYMAX    uint32
	HDTEMPLATE uint8
	ctx        context.Context
	budget     *decodeBudget
}

// NewPDDProc 创建模式字典解码器
// 返回: *PDDProc 模式字典解码器
func NewPDDProc() *PDDProc {
	return &PDDProc{}
}

// createGRDProc 创建通用区域解码器
// 返回: *GRDProc 通用区域解码器
func (p *PDDProc) createGRDProc() *GRDProc {
	width := (p.GRAYMAX + 1) * uint32(p.HDPW)
	height := uint32(p.HDPH)
	if width > JBig2MaxImageSize || height > JBig2MaxImageSize {
		return nil
	}
	grd := NewGRDProc()
	grd.MMR = p.HDMMR
	grd.GBW = width
	grd.GBH = height
	grd.ctx = p.ctx
	grd.budget = p.budget
	return grd
}

// DecodeArith 使用算术编码解码模式字典
// 入参: arithDecoder 算术解码器, gbContexts 上下文
// 返回: *PatternDict 模式字典, error 错误信息
func (p *PDDProc) DecodeArith(arithDecoder *ArithDecoder, gbContexts []ArithCtx) (*PatternDict, error) {
	if err := checkContext(p.ctx); err != nil {
		return nil, err
	}
	if arithDecoder == nil {
		return nil, errors.New("arith decoder is nil")
	}
	defer arithDecoder.syncStream()
	grd := p.createGRDProc()
	if grd == nil {
		return nil, errors.New("failed to create grdproc")
	}
	grd.GBTEMPLATE = p.HDTEMPLATE
	grd.TPGDON = false
	grd.USESKIP = false
	grd.GBAT[0] = -int8(p.HDPW)
	grd.GBAT[1] = 0
	if grd.GBTEMPLATE == 0 {
		grd.GBAT[2] = -3
		grd.GBAT[3] = -1
		grd.GBAT[4] = 2
		grd.GBAT[5] = -2
		grd.GBAT[6] = -2
		grd.GBAT[7] = -2
	}
	if _, err := p.budget.checkImage(int32(grd.GBW), int32(grd.GBH), false); err != nil {
		return nil, err
	}
	bhdc := acquirePooledImage(int32(grd.GBW), int32(grd.GBH))
	if bhdc == nil {
		return nil, errors.New("arith decoding failure")
	}
	defer releasePooledImage(bhdc)
	if _, err := grd.decodeArithClean(arithDecoder, gbContexts, bhdc); err != nil {
		if grd.err != nil {
			return nil, grd.err
		}
		return nil, errors.New("arith decoding failure")
	}
	return p.createPatternDict(bhdc), nil
}

// createPatternDict 构建模式字典
// 入参: bhdc 横向拼接全部模式的位图
// 返回: *PatternDict 模式字典
func (p *PDDProc) createPatternDict(bhdc *Image) *PatternDict {
	dict := NewPatternDict(p.GRAYMAX + 1)
	hdpw := int32(p.HDPW)
	hdph := int32(p.HDPH)
	for gray := uint32(0); gray <= p.GRAYMAX; gray++ {
		subImg := bhdc.SubImage(int32(gray)*hdpw, 0, hdpw, hdph)
		dict.HDPATS[gray] = subImg
	}
	return dict
}

// DecodeMMR 使用MMR解码模式字典
// 入参: stream 位流
// 返回: *PatternDict 模式字典, error 错误信息
func (p *PDDProc) DecodeMMR(stream *BitStream) (*PatternDict, error) {
	if err := checkContext(p.ctx); err != nil {
		return nil, err
	}
	grd := p.createGRDProc()
	if grd == nil {
		return nil, errors.New("failed to create grdproc")
	}
	if _, err := p.budget.checkImage(int32(grd.GBW), int32(grd.GBH), false); err != nil {
		return nil, err
	}
	bhdc := acquirePooledImage(int32(grd.GBW), int32(grd.GBH))
	if bhdc == nil {
		return nil, errors.New("mmr decoding failure")
	}
	defer releasePooledImage(bhdc)
	if grd.decodeMMRClean(bhdc, stream) == JBig2SegmentError {
		if grd.err != nil {
			return nil, grd.err
		}
		return nil, errors.New("mmr decoding failure")
	}
	return p.createPatternDict(bhdc), nil
}
