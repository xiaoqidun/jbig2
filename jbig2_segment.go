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
	"image"
	"image/color"
)

const (
	// JBig2SegmentHeaderUnparsed 段头尚未解析
	JBig2SegmentHeaderUnparsed JBig2SegmentState = 0
	// JBig2SegmentDataUnparsed 段数据尚未解析
	JBig2SegmentDataUnparsed JBig2SegmentState = 1
	// JBig2SegmentParseComplete 段解析完成
	JBig2SegmentParseComplete JBig2SegmentState = 2
	// JBig2SegmentPaused 段解析暂停
	JBig2SegmentPaused JBig2SegmentState = 3
	// JBig2SegmentError 段解析失败
	JBig2SegmentError JBig2SegmentState = 4
)

const (
	// JBig2VoidPointer 无解码结果
	JBig2VoidPointer JBig2ResultType = 0
	// JBig2ImagePointer 图像结果
	JBig2ImagePointer JBig2ResultType = 1
	// JBig2SymbolDictPointer 符号字典结果
	JBig2SymbolDictPointer JBig2ResultType = 2
	// JBig2PatternDictPointer 模式字典结果
	JBig2PatternDictPointer JBig2ResultType = 3
	// JBig2HuffmanTablePointer 霍夫曼表结果
	JBig2HuffmanTablePointer JBig2ResultType = 4
	// JBig2ColorPalettePointer 调色板结果
	JBig2ColorPalettePointer JBig2ResultType = 5
)

// JBig2SegmentState 段状态
type JBig2SegmentState int

// JBig2ResultType 段结果类型
type JBig2ResultType int

// SegmentFlags 段标志位
type SegmentFlags struct {
	Type                uint8
	PageAssociationSize bool
	DeferredNonRetain   bool
}

// Segment 保存段头、解析状态及解码结果
type Segment struct {
	colorImage               *image.NRGBA64
	retainBits               []bool
	memBytes                 uint64
	symbolsCharged           bool
	released                 bool
	Number                   uint32
	Flags                    SegmentFlags
	ReferredToSegmentCount   int32
	ReferredToSegmentNumbers []uint32
	PageAssociation          uint32
	DataLength               uint32
	HeaderLength             uint32
	DataOffset               uint32
	Key                      uint64
	State                    JBig2SegmentState
	ResultType               JBig2ResultType
	SymbolDict               *SymbolDict
	PatternDict              *PatternDict
	Image                    *Image
	HuffmanTable             *HuffmanTable
	ColorPalette             []color.NRGBA64
	GBContexts               []ArithCtx
	GRContexts               []ArithCtx
	gbContextsPooled         any
	grContextsPooled         any
}

// NewSegment 创建尚未解析的段
// 返回: *Segment 段
func NewSegment() *Segment {
	return &Segment{
		State:      JBig2SegmentHeaderUnparsed,
		ResultType: JBig2VoidPointer,
	}
}
