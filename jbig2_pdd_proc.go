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
	"math"
)

// patternEntryOverhead 估算单个模式子图的Image结构体与指针槽位内存开销
const patternEntryOverhead uint64 = 40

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

// createGRDProc 创建通用区域解码器并校验像素及模式字典峰值内存预算
// 返回: *GRDProc 通用区域解码器, uint64 拼接位图字节数, uint64 字典常驻字节数, error 错误信息
func (p *PDDProc) createGRDProc() (*GRDProc, uint64, uint64, error) {
	if p.HDPW == 0 || p.HDPH == 0 {
		return nil, 0, 0, errors.New("invalid pattern dimensions")
	}
	numPats := uint64(p.GRAYMAX) + 1
	width64 := numPats * uint64(p.HDPW)
	height := uint64(p.HDPH)
	maxMem := uint64(math.MaxInt)
	if p.budget != nil {
		if _, err := checkProduct("pixels", width64, height, p.budget.limits.MaxPixels); err != nil {
			return nil, 0, 0, err
		}
		maxMem = min(maxMem, p.budget.limits.MaxMemoryBytes)
	}
	if numPats > uint64(math.MaxInt)/8 {
		return nil, 0, 0, &LimitError{Resource: "memory", Limit: maxMem, Required: math.MaxUint64}
	}
	subStride := (uint64(p.HDPW) + 7) >> 3
	perPatBytes := subStride*height + patternEntryOverhead
	dictBytes, err := checkProduct("memory", numPats, perPatBytes, maxMem)
	if err != nil {
		return nil, 0, 0, err
	}
	if width64 > JBig2MaxImageSize || height > JBig2MaxImageSize {
		return nil, 0, 0, &LimitError{Resource: "pixels", Limit: uint64(JBig2MaxImageSize), Required: width64}
	}
	bhdcBytes, err := p.budget.imageBytes(int32(width64), int32(height), false)
	if err != nil {
		return nil, 0, 0, err
	}
	if dictBytes > math.MaxUint64-bhdcBytes {
		return nil, 0, 0, &LimitError{Resource: "memory", Limit: maxMem, Required: math.MaxUint64}
	}
	if err := p.budget.checkAddMemory(bhdcBytes + dictBytes); err != nil {
		return nil, 0, 0, err
	}
	grd := NewGRDProc()
	grd.MMR = p.HDMMR
	grd.GBW = uint32(width64)
	grd.GBH = uint32(height)
	grd.ctx = p.ctx
	grd.budget = p.budget
	return grd, bhdcBytes, dictBytes, nil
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
	grd, bhdcBytes, dictBytes, err := p.createGRDProc()
	if err != nil {
		return nil, err
	}
	grd.GBTEMPLATE = p.HDTEMPLATE
	grd.TPGDON = false
	grd.USESKIP = false
	grd.GBAT[0] = -int32(p.HDPW)
	grd.GBAT[1] = 0
	if grd.GBTEMPLATE == 0 {
		grd.GBAT[2] = -3
		grd.GBAT[3] = -1
		grd.GBAT[4] = 2
		grd.GBAT[5] = -2
		grd.GBAT[6] = -2
		grd.GBAT[7] = -2
	}
	if err := p.budget.reserveMemory(bhdcBytes); err != nil {
		return nil, err
	}
	defer p.budget.releaseMemory(bhdcBytes)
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
	if err := p.budget.checkAddMemory(dictBytes); err != nil {
		return nil, err
	}
	return p.createPatternDict(bhdc)
}

// createPatternDict 构建模式字典
// 入参: bhdc 横向拼接全部模式的位图
// 返回: *PatternDict 模式字典, error 错误信息
func (p *PDDProc) createPatternDict(bhdc *Image) (*PatternDict, error) {
	numPats := uint64(p.GRAYMAX) + 1
	dict := NewPatternDict(uint32(numPats))
	hdpw := int32(p.HDPW)
	hdph := int32(p.HDPH)
	for gray := uint64(0); gray < numPats; gray++ {
		if gray&63 == 0 {
			if err := checkContext(p.ctx); err != nil {
				return nil, err
			}
		}
		subImg := bhdc.SubImage(int32(gray)*hdpw, 0, hdpw, hdph)
		dict.HDPATS[gray] = subImg
	}
	return dict, nil
}

// DecodeMMR 使用MMR解码模式字典
// 入参: stream 位流
// 返回: *PatternDict 模式字典, error 错误信息
func (p *PDDProc) DecodeMMR(stream *BitStream) (*PatternDict, error) {
	if err := checkContext(p.ctx); err != nil {
		return nil, err
	}
	grd, bhdcBytes, dictBytes, err := p.createGRDProc()
	if err != nil {
		return nil, err
	}
	if err := p.budget.reserveMemory(bhdcBytes); err != nil {
		return nil, err
	}
	defer p.budget.releaseMemory(bhdcBytes)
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
	if err := p.budget.checkAddMemory(dictBytes); err != nil {
		return nil, err
	}
	return p.createPatternDict(bhdc)
}
