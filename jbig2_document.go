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
	"image/color"
	"io"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// 单页区域并发阈值与复用工作池参数常量
const (
	parallelRegionMinPixels uint64 = 4096
	parallelRegionMaxBatch  int    = 64
	regionPoolMaxWorkers    int    = 8
	regionPoolIdleTimeout          = 250 * time.Millisecond
)

// Result段解析与页面解码状态常量
const (
	// ResultSuccess 成功
	ResultSuccess Result = 0
	// ResultFailure 失败
	ResultFailure Result = 1
	// ResultEndReached 到达终点
	ResultEndReached Result = 2
	// ResultDecodeToBeContinued 继续解码
	ResultDecodeToBeContinued Result = 3
	// ResultPageCompleted 页面完成
	ResultPageCompleted Result = 4
)

// 批解码复用的有界小规模区域工作池及完成通道对象池
var (
	globalRegionPool   = &regionWorkerPool{ch: make(chan regionPoolTask, parallelRegionMaxBatch)}
	regionDoneChanPool = sync.Pool{New: func() any { return make(chan int, parallelRegionMaxBatch) }}
)

// Result 段解析的状态，包括成功、失败、继续解码及页面或数据结束
type Result int

// Document 文档上下文
type Document struct {
	stream           *BitStream
	globalContext    *Document
	segmentList      []*Segment
	segmentIndex     map[uint32]*Segment
	groupedLastRef   map[uint32]int
	page             *Image
	pagePooled       bool
	retainPage       bool
	colorPage        *image.NRGBA64
	referenceColors  bool
	pageInfoList     []*PageInfo
	segment          *Segment
	offset           uint32
	groupedOffset    uint32
	groupedIndex     int
	groupedParsed    bool
	inPage           bool
	pageWritten      bool
	pageDirtyMinY    int32
	pageDirtyMaxY    int32
	pageView         Image
	randomAccess     bool
	Grouped          bool
	OrgMode          int
	ctx              context.Context
	err              error
	currentPageAssoc uint32
	pageIndex        uint32
	knownPageCount   uint32
	workers          int
	regionOut        *regionDecodeResult
}

// PageInfo 页面信息段中的元数据
// Width和Height以像素为单位，Height为0xFFFFFFFF表示页面头未指定高度
// ResolutionX和ResolutionY保留页面头中的分辨率原始值
// DefaultPixelValue为黑白位图的默认像素值，true表示黑色
// IsStriped表示是否分条带，MaxStripeSize为页面头声明的最大条带高度
type PageInfo struct {
	Width             uint32
	Height            uint32
	ResolutionX       uint32
	ResolutionY       uint32
	DefaultPixelValue bool
	IsStriped         bool
	MaxStripeSize     uint16
}

// Globals 预解析的只读全局段集合，可由多个解码器并发复用
type Globals struct {
	segmentList  []*Segment
	segmentIndex map[uint32]*Segment
	hasData      bool
}

// scannedSegment 轻扫段头后记录的段元数据与数据区起始偏移
type scannedSegment struct {
	seg        Segment
	dataOffset uint32
}

// multiPagePlan 轻扫分析得到的多页可并行解码计划
type multiPagePlan struct {
	globalSegs []scannedSegment
	pages      [][]scannedSegment
}

// pageDecodeResult 并发单页解码产出结果
type pageDecodeResult struct {
	img      image.Image
	packed   PackedBitmap
	pageInfo *PageInfo
	err      error
}

// regionBatchItem 单页并发立即区域段任务元数据
type regionBatchItem struct {
	seg        *Segment
	dataOffset uint32
	groupedIdx int
}

// regionPoolTask 批解码复用工作池执行的单个区域解码任务
type regionPoolTask struct {
	doc             *Document
	ctx             context.Context
	item            regionBatchItem
	baseSegList     []*Segment
	baseSegIndex    map[uint32]*Segment
	directView      Image
	hasDirectView   bool
	directInitPixel bool
	directDirty     bool
	dst             *regionDecodeResult
	done            chan int
	idx             int
}

// regionWorkerPool 批解码复用的有界小规模区域并发工作池
type regionWorkerPool struct {
	ch      chan regionPoolTask
	workers atomic.Int32
}

// regionDecodeResult 单页并发区域段解码结果
type regionDecodeResult struct {
	ri              RegionInfo
	img             *Image
	rect            Rect
	hasRect         bool
	ret             Result
	err             error
	directView      *Image
	directInitPixel bool
	directDirty     bool
	usedDirect      bool
}

// NewDocument 创建文档对象
// data为不含文件头的段数据，不进行格式探测或自动解析全局段，完整文件使用NewDecoder
// 直接引用data和globalData，不复制段数据
// 入参: data 数据流, globalData 全局数据, randomAccess 是否允许前向段引用, littleEndian 小端序
// 返回: *Document 文档对象
func NewDocument(data []byte, globalData []byte, randomAccess bool, littleEndian bool) *Document {
	stream := NewBitStream(data, 0)
	stream.SetLittleEndian(littleEndian)
	doc := &Document{
		stream:       stream,
		segmentIndex: make(map[uint32]*Segment),
		randomAccess: randomAccess,
	}
	if len(globalData) > 0 {
		globalStream := NewBitStream(globalData, 0)
		globalStream.SetLittleEndian(littleEndian)
		doc.globalContext = &Document{
			stream:       globalStream,
			segmentIndex: make(map[uint32]*Segment),
		}
	}
	return doc
}

// GetHuffContextSize 获取通用区域算术解码上下文数量
// 模板0返回65536，模板1返回8192，模板2和3返回1024
// 入参: template 模板号，范围为0至3
// 返回: int 上下文数量
func GetHuffContextSize(template byte) int {
	if template == 0 {
		return 65536
	} else if template == 1 {
		return 8192
	}
	return 1024
}

// composeOpFromRegionFlags 从区域标志获取组合操作
// 入参: flags 区域标志
// 返回: ComposeOp 组合操作
func composeOpFromRegionFlags(flags uint8) ComposeOp {
	if (flags & 0x07) == 4 {
		return ComposeReplace
	}
	return ComposeOp(flags & 0x03)
}

// isPageRegionSegmentType 判断段类型是否依赖当前页面绘制上下文
// 入参: segType 段类型编号
// 返回: bool 是否为页面区域或条带控制段
func isPageRegionSegmentType(segType uint8) bool {
	switch segType {
	case 4, 6, 7, 20, 22, 23, 36, 38, 39, 40, 42, 43, 50:
		return true
	default:
		return false
	}
}

// isParallelImmediateRegionSeg 判断段是否为可并发解码至独立子位图的定长立即区域段
// 入参: seg 段
// 返回: bool 是否允许参与单页区域并发解码
func isParallelImmediateRegionSeg(seg *Segment) bool {
	if seg == nil || seg.DataLength == 0 || seg.DataLength == 0xFFFFFFFF {
		return false
	}
	switch seg.Flags.Type {
	case 6, 7, 22, 23, 38, 39:
		return true
	case 42, 43:
		return seg.ReferredToSegmentCount > 0
	default:
		return false
	}
}

// peekRegionInfo 预读立即区域段头17字节提取区域几何与标志信息，跳过彩色或非法尺寸区域
// 入参: data 原始段数据切片, dataOffset 段数据偏移, dataLen 段数据长度, littleEndian 是否小端序
// 返回: RegionInfo 区域头信息, bool 是否为合法黑白区域
func peekRegionInfo(data []byte, dataOffset, dataLen uint32, littleEndian bool) (RegionInfo, bool) {
	if dataLen < 17 || uint64(dataOffset)+uint64(dataLen) > uint64(len(data)) {
		return RegionInfo{}, false
	}
	raw := data[dataOffset : dataOffset+17]
	if raw[16]&0x08 != 0 {
		return RegionInfo{}, false
	}
	w := readUint32(raw[0:4], littleEndian)
	h := readUint32(raw[4:8], littleEndian)
	if w == 0 || h == 0 || w > 0x7FFFFFFF || h > 0x7FFFFFFF {
		return RegionInfo{}, false
	}
	return RegionInfo{
		Width:  int32(w),
		Height: int32(h),
		X:      int32(readUint32(raw[8:12], littleEndian)),
		Y:      int32(readUint32(raw[12:16], littleEndian)),
		Flags:  raw[16],
	}, true
}

// peekRegionPixels 预读立即区域段头17字节提取区域像素数，跳过彩色或非法尺寸区域
// 入参: data 原始段数据切片, dataOffset 段数据偏移, dataLen 段数据长度, littleEndian 是否小端序
// 返回: uint64 区域像素数, bool 是否可进入黑白并发批
func peekRegionPixels(data []byte, dataOffset, dataLen uint32, littleEndian bool) (uint64, bool) {
	ri, ok := peekRegionInfo(data, dataOffset, dataLen, littleEndian)
	if !ok {
		return 0, false
	}
	return uint64(ri.Width) * uint64(ri.Height), true
}

// releaseSegmentPooledContexts 清空并归还段持有的池化算术解码上下文数组
// 入参: seg 段
func releaseSegmentPooledContexts(seg *Segment) {
	if seg == nil {
		return
	}
	if seg.gbContextsPooled != nil {
		releaseArithCtx(seg.gbContextsPooled)
		seg.gbContextsPooled = nil
	}
	if seg.grContextsPooled != nil {
		releaseArithCtx(seg.grContextsPooled)
		seg.grContextsPooled = nil
	}
	seg.GBContexts = nil
	seg.GRContexts = nil
}

// cloneSegmentHeader 复制段头只读元数据用于单页独立解码
// 入参: src 源段头
// 返回: *Segment 干净的段副本
func cloneSegmentHeader(src *Segment) *Segment {
	return &Segment{
		retainBits:               src.retainBits,
		Number:                   src.Number,
		Flags:                    src.Flags,
		ReferredToSegmentCount:   src.ReferredToSegmentCount,
		ReferredToSegmentNumbers: src.ReferredToSegmentNumbers,
		PageAssociation:          src.PageAssociation,
		DataLength:               src.DataLength,
		HeaderLength:             src.HeaderLength,
		DataOffset:               src.DataOffset,
		Key:                      src.Key,
		State:                    JBig2SegmentDataUnparsed,
		ResultType:               JBig2VoidPointer,
	}
}

// refsHitDropped 检查段是否引用了批内已释放的延迟释放段
// 入参: seg 候选段, dropped 排除集合
// 返回: bool 是否冲突
func refsHitDropped(seg *Segment, dropped map[uint32]bool) bool {
	if len(dropped) == 0 {
		return false
	}
	for _, refNum := range seg.ReferredToSegmentNumbers {
		if dropped[refNum] {
			return true
		}
	}
	return false
}

// ensureWorkers 按目标并发度懒启动工作协程，总数受限于核数与小规模上限
// 入参: want 目标并发数
func (p *regionWorkerPool) ensureWorkers(want int) {
	capWorkers := int32(min(regionPoolMaxWorkers, runtime.GOMAXPROCS(0)))
	target := min(int32(want), capWorkers)
	for {
		cur := p.workers.Load()
		if cur >= target {
			return
		}
		if p.workers.CompareAndSwap(cur, cur+1) {
			go p.runWorker()
		}
	}
}

// submit 向有界工作池投递区域解码任务并保证存在活跃消费者
// 入参: task 区域任务, want 目标并发数
func (p *regionWorkerPool) submit(task regionPoolTask, want int) {
	p.ensureWorkers(want)
	p.ch <- task
	if p.workers.Load() == 0 {
		p.ensureWorkers(1)
	}
}

// runWorker 循环消费区域解码任务并在空闲超时后安全退出回收协程
func (p *regionWorkerPool) runWorker() {
	timer := time.NewTimer(regionPoolIdleTimeout)
	defer timer.Stop()
	for {
		select {
		case task := <-p.ch:
			var view *Image
			if task.hasDirectView {
				v := task.directView
				view = &v
			}
			*task.dst = task.doc.decodeImmediateRegionWorker(task.ctx, task.item, task.baseSegList, task.baseSegIndex, view, task.directInitPixel, task.directDirty)
			task.done <- task.idx
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(regionPoolIdleTimeout)
		case <-timer.C:
			p.workers.Add(-1)
			select {
			case task := <-p.ch:
				p.workers.Add(1)
				var view *Image
				if task.hasDirectView {
					v := task.directView
					view = &v
				}
				*task.dst = task.doc.decodeImmediateRegionWorker(task.ctx, task.item, task.baseSegList, task.baseSegIndex, view, task.directInitPixel, task.directDirty)
				task.done <- task.idx
				timer.Reset(regionPoolIdleTimeout)
			default:
				return
			}
		}
	}
}

// attachDocument 为页面文档构造共享只读全局段索引的轻量外壳
// 入参: ctx 上下文
// 返回: *Document 轻量全局段文档
func (g *Globals) attachDocument(ctx context.Context) *Document {
	if g == nil || !g.hasData {
		return nil
	}
	return &Document{
		segmentList:  g.segmentList,
		segmentIndex: g.segmentIndex,
		ctx:          ctx,
	}
}

// GetSegments 获取段列表
// 返回当前保留段的内部切片而非副本，后续解码或释放页面段会改变列表及段数据
// 返回: []*Segment 段列表
func (d *Document) GetSegments() []*Segment {
	return d.segmentList
}

// GetGlobalContext 获取全局段文档
// 返回内部对象而非副本，不含全局段时返回nil
// 返回: *Document 全局段文档
func (d *Document) GetGlobalContext() *Document {
	return d.globalContext
}

// GetPageInfo 获取已解析的页面信息
// 按页面信息段的解析顺序查询，不推进解码，返回值为副本
// 页面头未指定高度时保留0xFFFFFFFF，实际尺寸以解码图像为准
// 入参: index 从0开始的页面索引，不是段中的页面编号
// 返回: PageInfo 页面信息, bool 是否存在，索引无效或尚未解析时返回零值和false
func (d *Document) GetPageInfo(index int) (PageInfo, bool) {
	if index < 0 || index >= len(d.pageInfoList) {
		return PageInfo{}, false
	}
	return *d.pageInfoList[index], true
}

// DecodePacked 解码下一页并直接返回只读1位打包黑白位图视图
// 黑白页面零拷贝返回1位打包视图（Inverted为true，0为白色、1为黑色）
// 彩色页面返回ErrColorPage，页面耗尽时返回io.EOF，后续解码不会修改已返回的位图
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func (d *Document) DecodePacked() (PackedBitmap, error) {
	return d.DecodePackedContext(nil)
}

// DecodePackedContext 在上下文约束内解码下一页并直接返回只读1位打包黑白位图视图
// ctx为nil时沿用文档已有上下文，彩色页面返回ErrColorPage，页面耗尽时返回io.EOF
// 入参: ctx 上下文
// 返回: PackedBitmap 只读打包位图视图, error 错误信息
func (d *Document) DecodePackedContext(ctx context.Context) (PackedBitmap, error) {
	if d == nil {
		return PackedBitmap{}, errors.New("document not initialized")
	}
	if ctx != nil {
		prevCtx := d.ctx
		d.ctx = ctx
		var prevGlobalCtx context.Context
		if d.globalContext != nil {
			prevGlobalCtx = d.globalContext.ctx
			d.globalContext.ctx = ctx
		}
		defer func() {
			d.ctx = prevCtx
			if d.globalContext != nil {
				d.globalContext.ctx = prevGlobalCtx
			}
		}()
	}
	prevRetain := d.retainPage
	d.retainPage = true
	defer func() { d.retainPage = prevRetain }()
	if err := d.stepToNextPage(); err != nil {
		return PackedBitmap{}, err
	}
	d.pageIndex++
	if d.colorPage != nil {
		d.releaseCurrentPage()
		return PackedBitmap{}, ErrColorPage
	}
	bm := d.page.PackedBitmap()
	d.pagePooled = false
	d.releaseCurrentPage()
	return bm, nil
}

// decodeGlobalSegments 顺序解析当前文档中的全部全局段
// 返回: error 错误信息
func (d *Document) decodeGlobalSegments() error {
	for {
		if err := checkContext(d.ctx); err != nil {
			return err
		}
		res := d.DecodeSequential()
		if res == ResultEndReached {
			return nil
		}
		if res == ResultFailure {
			if d.err != nil {
				return d.err
			}
			return errors.New("failed to parse global segments")
		}
	}
}

// stepToNextPage 顺序推进文档解码直到当前页完成或流结束
// 返回: error 错误信息，无更多页面时返回io.EOF
func (d *Document) stepToNextPage() error {
	if d.globalContext != nil && d.globalContext.stream != nil &&
		d.globalContext.stream.GetOffset() == 0 && d.globalContext.stream.GetByteLeft() > 0 &&
		len(d.globalContext.segmentList) == 0 {
		if err := d.parseGlobalSegments(); err != nil {
			return err
		}
	}
	for {
		if err := checkContext(d.ctx); err != nil {
			return err
		}
		res := d.DecodeSequential()
		switch res {
		case ResultEndReached:
			if !d.inPage || d.page == nil {
				return io.EOF
			}
			d.inPage = false
			return nil
		case ResultPageCompleted:
			if d.page == nil {
				return errors.New("page completed but no image found")
			}
			return nil
		case ResultFailure:
			if d.err != nil {
				return d.err
			}
			return errors.New("decoding failed")
		}
	}
}

// releasePageBitmap 释放尚未移交调用方的池化页位图缓冲
func (d *Document) releasePageBitmap() {
	if d.pagePooled && d.page != nil {
		releasePooledImage(d.page)
	}
	d.page = nil
	d.pagePooled = false
	d.pageView = Image{}
}

// releaseCurrentPage 释放当前页面关联段并重置页面缓存
func (d *Document) releaseCurrentPage() {
	pageAssoc := d.currentPageAssoc
	if pageAssoc == 0 {
		pageAssoc = d.pageIndex
	}
	d.ReleasePageSegments(pageAssoc)
	d.releasePageBitmap()
	d.colorPage = nil
}

// fail 记录结构化错误并返回失败状态
// 入参: err 错误信息
// 返回: Result 失败状态
func (d *Document) fail(err error) Result {
	if d.err == nil && err != nil {
		d.err = err
	}
	return ResultFailure
}

// releaseSegmentData 清空段内解码数据并归还池化资源
// 入参: seg 段
func (d *Document) releaseSegmentData(seg *Segment) {
	if seg == nil || seg.released {
		return
	}
	if seg.SymbolDict != nil {
		seg.SymbolDict.releaseSlabs()
	}
	seg.Image = nil
	seg.colorImage = nil
	seg.ColorPalette = nil
	seg.PatternDict = nil
	seg.SymbolDict = nil
	seg.HuffmanTable = nil
	releaseSegmentPooledContexts(seg)
	seg.retainBits = nil
	seg.ReferredToSegmentNumbers = nil
	seg.released = true
}

// addSegment 追加段并维护按编号查找索引
// 入参: seg 段
func (d *Document) addSegment(seg *Segment) {
	d.segmentList = append(d.segmentList, seg)
	if d.segmentIndex == nil {
		d.segmentIndex = make(map[uint32]*Segment)
	}
	if _, exists := d.segmentIndex[seg.Number]; !exists {
		d.segmentIndex[seg.Number] = seg
	}
}

// releaseDeferredNonRetained 按保留标志释放不再被引用的延迟释放段
// 入参: seg 当前段, currentIndex 分组模式下的段索引，顺序模式为-1
func (d *Document) releaseDeferredNonRetained(seg *Segment, currentIndex int) {
	if seg == nil || len(seg.retainBits) == 0 || d.segmentIndex == nil {
		return
	}
	for i, refNum := range seg.ReferredToSegmentNumbers {
		if i >= len(seg.retainBits) || seg.retainBits[i] {
			continue
		}
		refSeg := d.segmentIndex[refNum]
		if refSeg == nil || !refSeg.Flags.DeferredNonRetain || refSeg.released {
			continue
		}
		if currentIndex >= 0 && d.groupedLastRef != nil {
			if lastIdx, ok := d.groupedLastRef[refNum]; ok && currentIndex < lastIdx {
				continue
			}
		}
		d.releaseSegmentData(refSeg)
		delete(d.segmentIndex, refNum)
	}
}

// ParseSegmentHeader 解析段头
// 入参: segment 段
// 返回: Result 解析状态
func (d *Document) ParseSegmentHeader(segment *Segment) Result {
	if err := checkContext(d.ctx); err != nil {
		return d.fail(err)
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		segment.Number = val
	}
	var flags byte
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	segment.Flags.Type = flags & 0x3F
	segment.Flags.PageAssociationSize = (flags & 0x40) != 0
	segment.Flags.DeferredNonRetain = (flags & 0x80) != 0
	cSSize := 1
	if segment.Number > 65536 {
		cSSize = 4
	} else if segment.Number > 256 {
		cSSize = 2
	}
	cPSize := 1
	if segment.Flags.PageAssociationSize {
		cPSize = 4
	}
	cTemp := d.stream.GetCurByte()
	if (cTemp >> 5) == 7 {
		var count uint32
		if val, err := d.stream.ReadInteger(); err != nil {
			return ResultFailure
		} else {
			count = val
		}
		count &= 0x1FFFFFFF
		bytesToSkip := (uint64(count) + 1 + 7) / 8
		needBytes := bytesToSkip + uint64(count)*uint64(cSSize) + uint64(cPSize) + 4
		if needBytes > uint64(d.stream.GetByteLeft()) || uint64(count) > uint64(math.MaxInt)/4 {
			return ResultFailure
		}
		segment.ReferredToSegmentCount = int32(count)
		retainBytes := d.stream.GetPointer()[:bytesToSkip]
		d.stream.AddOffset(uint32(bytesToSkip))
		if segment.ReferredToSegmentCount > 0 {
			segment.retainBits = make([]bool, segment.ReferredToSegmentCount)
			for i := int32(0); i < segment.ReferredToSegmentCount; i++ {
				if i&63 == 0 {
					if err := checkContext(d.ctx); err != nil {
						return d.fail(err)
					}
				}
				bitIdx := uint64(i) + 1
				segment.retainBits[i] = (retainBytes[bytesToSkip-1-bitIdx/8] & (1 << uint(bitIdx%8))) != 0
			}
		}
	} else {
		if val, err := d.stream.Read1Byte(); err != nil {
			return ResultFailure
		} else {
			cTemp = val
		}
		segment.ReferredToSegmentCount = int32(cTemp >> 5)
		if segment.ReferredToSegmentCount > 4 {
			return ResultFailure
		}
		if segment.ReferredToSegmentCount > 0 {
			segment.retainBits = make([]bool, segment.ReferredToSegmentCount)
			for i := int32(0); i < segment.ReferredToSegmentCount; i++ {
				segment.retainBits[i] = (cTemp & (1 << uint(i+1))) != 0
			}
		}
	}
	if segment.ReferredToSegmentCount > 0 {
		segment.ReferredToSegmentNumbers = make([]uint32, segment.ReferredToSegmentCount)
		for i := int32(0); i < segment.ReferredToSegmentCount; i++ {
			if i&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return d.fail(err)
				}
			}
			switch cSSize {
			case 1:
				if val, err := d.stream.Read1Byte(); err != nil {
					return ResultFailure
				} else {
					segment.ReferredToSegmentNumbers[i] = uint32(val)
				}
			case 2:
				if val, err := d.stream.ReadShortInteger(); err != nil {
					return ResultFailure
				} else {
					segment.ReferredToSegmentNumbers[i] = uint32(val)
				}
			case 4:
				if val, err := d.stream.ReadInteger(); err != nil {
					return ResultFailure
				} else {
					segment.ReferredToSegmentNumbers[i] = val
				}
			}
			if !d.randomAccess && segment.ReferredToSegmentNumbers[i] >= segment.Number {
				return ResultFailure
			}
		}
	}
	if cPSize == 1 {
		if val, err := d.stream.Read1Byte(); err != nil {
			return ResultFailure
		} else {
			segment.PageAssociation = uint32(val)
		}
	} else {
		if val, err := d.stream.ReadInteger(); err != nil {
			return ResultFailure
		} else {
			segment.PageAssociation = val
		}
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		segment.DataLength = val
	}
	segment.Key = d.stream.GetKey()
	segment.DataOffset = d.stream.GetOffset()
	segment.State = JBig2SegmentDataUnparsed
	return ResultSuccess
}

// FindSegmentByNumber 按编号查找段
// 优先查询全局段，返回内部对象而非副本，未找到时返回nil
// 入参: number 段编号
// 返回: *Segment 段
func (d *Document) FindSegmentByNumber(number uint32) *Segment {
	if d.globalContext != nil {
		if seg := d.globalContext.FindSegmentByNumber(number); seg != nil {
			return seg
		}
	}
	return d.segmentIndex[number]
}

// ParseSegmentData 解析段数据
// 入参: segment 段
// 返回: Result 解析状态
func (d *Document) ParseSegmentData(segment *Segment) Result {
	if err := checkContext(d.ctx); err != nil {
		return d.fail(err)
	}
	if segment.DataLength != 0xFFFFFFFF && segment.DataLength > d.stream.GetByteLeft() {
		return ResultFailure
	}
	if segment.DataLength != 0xFFFFFFFF {
		data := d.stream.data
		d.stream.data = data[:d.stream.GetOffset()+segment.DataLength]
		defer func() { d.stream.data = data }()
	}
	var ret Result
	switch segment.Flags.Type {
	case 0:
		ret = d.parseSymbolDict(segment)
	case 4, 6, 7:
		if !d.inPage {
			return ResultFailure
		}
		ret = d.parseTextRegion(segment)
	case 16:
		ret = d.parsePatternDict(segment)
	case 20, 22, 23:
		if !d.inPage {
			return ResultFailure
		}
		ret = d.parseHalftoneRegion(segment)
	case 36, 38, 39:
		if !d.inPage {
			return ResultFailure
		}
		ret = d.parseGenericRegion(segment)
	case 40, 42, 43:
		if !d.inPage {
			return ResultFailure
		}
		ret = d.parseGenericRefinementRegion(segment)
	case 48:
		ret = d.parsePageInfo(segment)
	case 49:
		d.inPage = false
		return ResultPageCompleted
	case 50:
		ret = d.parseEndOfStripe()
	case 51:
		return ResultEndReached
	case 52:
		d.stream.AddOffset(segment.DataLength)
		ret = ResultSuccess
	case 53:
		ret = d.parseTable(segment)
	case 54:
		ret = d.parseColorPalette(segment)
	case 62:
		d.stream.AddOffset(segment.DataLength)
		ret = ResultSuccess
	default:
		d.stream.AddOffset(segment.DataLength)
		ret = ResultSuccess
	}
	return ret
}

// parsePageInfoConfig 从当前流位置解析首页信息元数据并返回配置，需要完整解码回退时返回false
// 入参: dataLen 段数据长度
// 返回: image.Config 图像配置, bool 是否完成判定, error 错误信息
func (d *Document) parsePageInfoConfig(dataLen uint32) (image.Config, bool, error) {
	if dataLen < 19 || dataLen > d.stream.GetByteLeft() {
		return image.Config{}, false, nil
	}
	w, err := d.stream.ReadInteger()
	if err != nil {
		return image.Config{}, false, nil
	}
	h, err := d.stream.ReadInteger()
	if err != nil {
		return image.Config{}, false, nil
	}
	if _, err := d.stream.ReadInteger(); err != nil {
		return image.Config{}, false, nil
	}
	if _, err := d.stream.ReadInteger(); err != nil {
		return image.Config{}, false, nil
	}
	flags, err := d.stream.Read1Byte()
	if err != nil {
		return image.Config{}, false, nil
	}
	if _, err := d.stream.ReadShortInteger(); err != nil {
		return image.Config{}, false, nil
	}
	if w == 0 || w > math.MaxInt32 || h == 0 || h == 0xFFFFFFFF || h > math.MaxInt32 {
		return image.Config{}, false, nil
	}
	isColor := (flags & 0x80) != 0
	if _, _, ok := imageDataSize(int32(w), int32(h)); !ok {
		return image.Config{}, true, errors.New("image size overflow")
	}
	if isColor && uint64(w)*uint64(h) > uint64(math.MaxInt)/8 {
		return image.Config{}, true, errors.New("image size overflow")
	}
	var model color.Model = color.GrayModel
	if isColor {
		model = color.NRGBA64Model
	}
	return image.Config{
		ColorModel: model,
		Width:      int(w),
		Height:     int(h),
	}, true, nil
}

// peekFirstPageConfig 仅扫描段头与首页信息段获取图像配置，跳过前置符号字典等像素解码
// 返回: image.Config 图像配置, bool 是否完成判定, error 错误信息
func (d *Document) peekFirstPageConfig() (image.Config, bool, error) {
	if err := checkContext(d.ctx); err != nil {
		return image.Config{}, true, err
	}
	if d.stream.GetByteLeft() <= 0 {
		return image.Config{}, false, nil
	}
	startOffset := d.stream.GetOffset()
	reset := func() (image.Config, bool, error) {
		d.stream.SetOffset(startOffset)
		return image.Config{}, false, nil
	}
	if d.Grouped {
		type headerEntry struct {
			segType byte
			dataLen uint32
		}
		var headers []headerEntry
		for d.stream.GetByteLeft() > 0 {
			if len(headers)&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return image.Config{}, true, err
				}
			}
			var seg Segment
			if d.ParseSegmentHeader(&seg) != ResultSuccess {
				if d.err != nil {
					return image.Config{}, true, d.err
				}
				return reset()
			}
			headers = append(headers, headerEntry{segType: seg.Flags.Type, dataLen: seg.DataLength})
			if seg.Flags.Type == 51 {
				break
			}
		}
		dataOffset := d.stream.GetOffset()
		totalLen := uint32(len(d.stream.data))
		for idx, entry := range headers {
			if idx&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return image.Config{}, true, err
				}
			}
			if entry.segType == 51 {
				break
			}
			if entry.segType == 48 {
				d.stream.SetOffset(dataOffset)
				cfg, ok, err := d.parsePageInfoConfig(entry.dataLen)
				if !ok {
					return reset()
				}
				return cfg, true, err
			}
			if entry.dataLen == 0xFFFFFFFF || entry.dataLen > totalLen-dataOffset {
				return reset()
			}
			dataOffset += entry.dataLen
		}
		return reset()
	}
	for steps := 0; d.stream.GetByteLeft() > 0; steps++ {
		if steps&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return image.Config{}, true, err
			}
		}
		var seg Segment
		if d.ParseSegmentHeader(&seg) != ResultSuccess {
			if d.err != nil {
				return image.Config{}, true, d.err
			}
			return reset()
		}
		if seg.Flags.Type == 51 {
			return reset()
		}
		if seg.Flags.Type == 48 {
			cfg, ok, err := d.parsePageInfoConfig(seg.DataLength)
			if !ok {
				return reset()
			}
			return cfg, true, err
		}
		if seg.DataLength == 0xFFFFFFFF || seg.DataLength > d.stream.GetByteLeft() {
			return reset()
		}
		d.stream.AddOffset(seg.DataLength)
	}
	return reset()
}

// DecodeSequential 按顺序解析段，直到当前页完成或遇到错误
// 返回: Result 解析状态
func (d *Document) DecodeSequential() Result {
	if err := checkContext(d.ctx); err != nil {
		return d.fail(err)
	}
	if d.stream.GetByteLeft() <= 0 {
		return ResultEndReached
	}
	if d.Grouped {
		return d.decodeGrouped()
	}
	for d.stream.GetByteLeft() > 0 {
		if err := checkContext(d.ctx); err != nil {
			return d.fail(err)
		}
		if d.segment == nil {
			d.segment = NewSegment()
			ret := d.ParseSegmentHeader(d.segment)
			if ret != ResultSuccess {
				d.segment = nil
				return ret
			}
			d.offset = d.stream.GetOffset()
			if regionWorkers := d.effectiveRegionWorkers(); regionWorkers > 1 {
				if batch, ok := d.collectSequentialRegionBatch(d.segment, d.offset); ok {
					d.segment = nil
					if bRet := d.decodeImmediateRegionBatch(batch, regionWorkers, false, true); bRet != ResultSuccess {
						return bRet
					}
					continue
				}
			}
		}
		ret := d.ParseSegmentData(d.segment)
		if ret == ResultEndReached || ret == ResultPageCompleted {
			d.addSegment(d.segment)
			d.segment = nil
			return ret
		}
		if ret != ResultSuccess {
			d.segment = nil
			return ret
		}
		if d.segment.DataLength != 0xFFFFFFFF {
			d.stream.SetOffset(d.offset + d.segment.DataLength)
		} else {
			d.stream.AddOffset(4)
		}
		seg := d.segment
		d.addSegment(seg)
		d.releaseDeferredNonRetained(seg, -1)
		d.segment = nil
	}
	return ResultSuccess
}

// decodeGrouped 先解析段头，再按段偏移解码当前页数据
// 返回: Result 解析状态
func (d *Document) decodeGrouped() Result {
	if !d.groupedParsed {
		d.groupedLastRef = make(map[uint32]int)
		for d.stream.GetByteLeft() > 0 {
			if len(d.segmentList)&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return d.fail(err)
				}
			}
			seg := NewSegment()
			ret := d.ParseSegmentHeader(seg)
			if ret != ResultSuccess {
				return ret
			}
			idx := len(d.segmentList)
			d.addSegment(seg)
			for _, refNum := range seg.ReferredToSegmentNumbers {
				d.groupedLastRef[refNum] = idx
			}
			if seg.Flags.Type == 51 {
				break
			}
		}
		d.groupedOffset = d.stream.GetOffset()
		d.groupedParsed = true
	}
	for d.groupedIndex < len(d.segmentList) {
		if err := checkContext(d.ctx); err != nil {
			return d.fail(err)
		}
		seg := d.segmentList[d.groupedIndex]
		if seg.Flags.Type == 51 {
			d.groupedIndex++
			return ResultEndReached
		}
		if seg.DataLength == 0 && seg.Flags.Type != 49 {
			d.groupedIndex++
			continue
		}
		if regionWorkers := d.effectiveRegionWorkers(); regionWorkers > 1 {
			if batch, ok := d.collectGroupedRegionBatch(); ok {
				if bRet := d.decodeImmediateRegionBatch(batch, regionWorkers, true, false); bRet != ResultSuccess {
					return bRet
				}
				continue
			}
		}
		d.stream.SetOffset(d.groupedOffset)
		d.segment = seg
		d.offset = d.groupedOffset
		ret := d.ParseSegmentData(seg)
		if ret == ResultFailure {
			return ResultFailure
		}
		if seg.DataLength != 0xFFFFFFFF {
			d.groupedOffset += seg.DataLength
			d.stream.SetOffset(d.groupedOffset)
		} else {
			d.stream.AddOffset(4)
			d.groupedOffset = d.stream.GetOffset()
		}
		d.releaseDeferredNonRetained(seg, d.groupedIndex)
		d.segment = nil
		d.groupedIndex++
		if ret == ResultPageCompleted || ret == ResultEndReached {
			return ret
		}
	}
	return ResultEndReached
}

// parseSymbolDict 解析符号字典段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseSymbolDict(segment *Segment) Result {
	refNumbers := segment.ReferredToSegmentNumbers
	var flags uint16
	if val, err := d.stream.ReadShortInteger(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	sdd := NewSDDProc()
	sdd.SDHUFF = (flags & 0x0001) != 0
	sdd.SDREFAGG = (flags & 0x0002) != 0
	sdd.SDTEMPLATE = uint8((flags >> 10) & 0x0003)
	sdd.SDRTEMPLATE = (flags & 0x1000) != 0
	if sdd.SDREFAGG && len(refNumbers) == 0 {
		if ref := d.findImplicitSymbolDict(segment.PageAssociation); ref != nil {
			refNumbers = []uint32{ref.Number}
			sdd.implicitRefinement = true
		}
	}
	if !sdd.SDHUFF {
		dwTemp := 2
		if sdd.SDTEMPLATE == 0 {
			dwTemp = 8
		}
		for i := 0; i < dwTemp; i++ {
			if val, err := d.stream.Read1Byte(); err != nil {
				return ResultFailure
			} else {
				sdd.SDAT[i] = int8(val)
			}
		}
	}
	if sdd.SDREFAGG && !sdd.SDRTEMPLATE {
		for i := 0; i < 4; i++ {
			if val, err := d.stream.Read1Byte(); err != nil {
				return ResultFailure
			} else {
				sdd.SDRAT[i] = int8(val)
			}
		}
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		sdd.SDNUMEXSYMS = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		sdd.SDNUMNEWSYMS = val
	}
	var totalInSyms uint64
	var singleDict *SymbolDict
	dictCount := 0
	for idx, refNum := range refNumbers {
		if idx&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return d.fail(err)
			}
		}
		seg := d.FindSegmentByNumber(refNum)
		if seg == nil {
			return ResultFailure
		}
		if seg.Flags.Type == 0 && seg.SymbolDict != nil {
			add := uint64(len(seg.SymbolDict.Images))
			if add > math.MaxUint32-totalInSyms {
				return ResultFailure
			}
			totalInSyms += add
			singleDict = seg.SymbolDict
			dictCount++
		}
	}
	totalSyms64 := totalInSyms + uint64(sdd.SDNUMNEWSYMS)
	if totalSyms64 > math.MaxUint32 || uint64(sdd.SDNUMEXSYMS) > totalSyms64 {
		return ResultFailure
	}
	if dictCount == 1 {
		sdd.SDINSYMS = singleDict.Images
	} else if totalInSyms > 0 {
		if totalInSyms > uint64(math.MaxInt)/8 {
			return ResultFailure
		}
		inputSymbols := make([]*Image, int(totalInSyms))
		pos := 0
		for idx, refNum := range refNumbers {
			if idx&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return d.fail(err)
				}
			}
			seg := d.FindSegmentByNumber(refNum)
			if seg != nil && seg.Flags.Type == 0 && seg.SymbolDict != nil {
				pos += copy(inputSymbols[pos:], seg.SymbolDict.Images)
			}
		}
		sdd.SDINSYMS = inputSymbols
	}
	sdd.SDNUMINSYMS = uint32(totalInSyms)
	if sdd.SDHUFF {
		cSDHUFFDH := (flags >> 2) & 0x0003
		cSDHUFFDW := (flags >> 4) & 0x0003
		cSDHUFFBMSIZE := (flags >> 6) & 0x0001
		cSDHUFFAGGINST := (flags >> 7) & 0x0001
		if cSDHUFFDH == 2 || cSDHUFFDW == 2 {
			return ResultFailure
		}
		var tableSegments []*Segment
		for _, refNum := range refNumbers {
			seg := d.FindSegmentByNumber(refNum)
			if seg != nil && seg.Flags.Type == 53 {
				tableSegments = append(tableSegments, seg)
			}
		}
		tableIdx := 0
		if cSDHUFFDH == 0 {
			sdd.SDHUFFDH = standardTable(4)
		} else if cSDHUFFDH == 1 {
			sdd.SDHUFFDH = standardTable(5)
		} else {
			if tableIdx < len(tableSegments) {
				sdd.SDHUFFDH = tableSegments[tableIdx].HuffmanTable
				tableIdx++
			} else {
				return ResultFailure
			}
		}
		if cSDHUFFDW == 0 {
			sdd.SDHUFFDW = standardTable(2)
		} else if cSDHUFFDW == 1 {
			sdd.SDHUFFDW = standardTable(3)
		} else {
			if tableIdx < len(tableSegments) {
				sdd.SDHUFFDW = tableSegments[tableIdx].HuffmanTable
				tableIdx++
			} else {
				return ResultFailure
			}
		}
		if cSDHUFFBMSIZE == 0 {
			sdd.SDHUFFBMSIZE = standardTable(1)
		} else {
			if tableIdx < len(tableSegments) {
				sdd.SDHUFFBMSIZE = tableSegments[tableIdx].HuffmanTable
				tableIdx++
			} else {
				return ResultFailure
			}
		}
		if sdd.SDREFAGG {
			if cSDHUFFAGGINST == 0 {
				sdd.SDHUFFAGGINST = standardTable(1)
			} else {
				if tableIdx < len(tableSegments) {
					sdd.SDHUFFAGGINST = tableSegments[tableIdx].HuffmanTable
					tableIdx++
				} else {
					return ResultFailure
				}
			}
		}
	}
	gbContextSize := 0
	grContextSize := 0
	if !sdd.SDHUFF {
		gbContextSize = GetHuffContextSize(sdd.SDTEMPLATE)
	}
	if sdd.SDREFAGG {
		if sdd.SDRTEMPLATE {
			grContextSize = 1024
		} else {
			grContextSize = 8192
		}
	}
	contextUsed := (flags & 0x0100) != 0
	contextRetain := (flags & 0x0200) != 0
	gbContexts, gbPooled := acquireArithCtx(gbContextSize)
	grContexts, grPooled := acquireArithCtx(grContextSize)
	if !contextRetain {
		defer releaseArithCtx(gbPooled)
		defer releaseArithCtx(grPooled)
	}
	if contextUsed {
		for i := len(refNumbers) - 1; i >= 0; i-- {
			refSeg := d.FindSegmentByNumber(refNumbers[i])
			if refSeg == nil || refSeg.Flags.Type != 0 {
				continue
			}
			if len(refSeg.GBContexts) == gbContextSize {
				copy(gbContexts, refSeg.GBContexts)
			}
			if len(refSeg.GRContexts) == grContextSize {
				copy(grContexts, refSeg.GRContexts)
			}
			break
		}
	}
	sdd.ctx = d.ctx
	var err error
	if sdd.SDHUFF {
		segment.SymbolDict, err = sdd.DecodeHuffman(d.stream, gbContexts, grContexts)
		d.stream.AlignByte()
	} else {
		var arithDecoder ArithDecoder
		arithDecoder.reset(d.stream)
		segment.SymbolDict, err = sdd.DecodeArith(&arithDecoder, gbContexts, grContexts)
		arithDecoder.syncStream()
		d.stream.AlignByte()
		d.stream.AddOffset(2)
	}
	if err != nil {
		if contextRetain {
			releaseArithCtx(gbPooled)
			releaseArithCtx(grPooled)
		}
		return d.fail(err)
	}
	if segment.SymbolDict != nil && segment.SymbolDict.inheritedCount > 0 {
		for _, refNum := range refNumbers {
			refSeg := d.FindSegmentByNumber(refNum)
			if refSeg != nil && refSeg.Flags.Type == 0 && refSeg.SymbolDict != nil {
				segment.SymbolDict.inheritSlabGroups(refSeg.SymbolDict)
			}
		}
	}
	if contextRetain {
		segment.GBContexts = gbContexts
		segment.GRContexts = grContexts
		segment.gbContextsPooled = gbPooled
		segment.grContextsPooled = grPooled
	}
	segment.ResultType = JBig2SymbolDictPointer
	return ResultSuccess
}

// findImplicitSymbolDict 查找同页可隐式引用的符号字典
// 入参: page 页号
// 返回: *Segment 符号字典段
func (d *Document) findImplicitSymbolDict(page uint32) *Segment {
	for i := len(d.segmentList) - 1; i >= 0; i-- {
		seg := d.segmentList[i]
		if seg.PageAssociation == page && seg.SymbolDict != nil {
			if seg.SymbolDict.implicitReferences {
				return seg
			}
			return nil
		}
	}
	return nil
}

// ParseRegionInfo 解析区域信息
// 入参: ri 区域信息
// 返回: Result 解析状态
func (d *Document) ParseRegionInfo(ri *RegionInfo) Result {
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		ri.Width = int32(val)
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		ri.Height = int32(val)
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		ri.X = int32(val)
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		ri.Y = int32(val)
	}
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		ri.Flags = val
	}
	if ri.Flags&0x08 != 0 && d.colorPage == nil {
		return ResultFailure
	}
	return ResultSuccess
}

// pageRegionClean 判断纵坐标半开区间[y, y+h)是否与当前页面已写纵坐标包络完全不相交
// 入参: y 区域起始行, h 区域高度
// 返回: bool 该水平区间是否尚未被写入
func (d *Document) pageRegionClean(y, h int32) bool {
	if !d.pageWritten {
		return true
	}
	return y >= d.pageDirtyMaxY || int64(y)+int64(h) <= int64(d.pageDirtyMinY)
}

// recordPageDirty 合并新写入区域的纵坐标包络区间
// 入参: y 区域起始行, h 区域高度
func (d *Document) recordPageDirty(y, h int32) {
	if h <= 0 {
		return
	}
	start := max(int64(y), 0)
	end := int64(y) + int64(h)
	if end <= 0 {
		return
	}
	if end > math.MaxInt32 {
		end = math.MaxInt32
	}
	y0 := int32(start)
	y1 := int32(end)
	if !d.pageWritten {
		d.pageWritten = true
		d.pageDirtyMinY = y0
		d.pageDirtyMaxY = y1
		return
	}
	if y0 < d.pageDirtyMinY {
		d.pageDirtyMinY = y0
	}
	if y1 > d.pageDirtyMaxY {
		d.pageDirtyMaxY = y1
	}
}

// canDirectDecodeOp 检查给定组合操作与区域脏状态是否允许原地零拷贝直写及是否需预填充
// 入参: op 组合操作, pageDefPixel 页面默认像素值, regionDefPixel 区域默认像素值, clean 目标区间是否干净
// 返回: bool 是否允许直写, bool 写入前是否需按区域默认像素填充
func canDirectDecodeOp(op ComposeOp, pageDefPixel, regionDefPixel, clean bool) (bool, bool) {
	if op == ComposeReplace {
		return true, !clean || pageDefPixel != regionDefPixel
	}
	if !clean {
		return false, false
	}
	if pageDefPixel {
		if op == ComposeAnd || op == ComposeXnor {
			return true, !regionDefPixel
		}
		return false, false
	}
	if op == ComposeOr || op == ComposeXor {
		return true, regionDefPixel
	}
	return false, false
}

// pageStripeView 构造当前页面指定全宽水平条带的零拷贝位图视图
// 入参: y 条带起始行, h 条带高度, strictCap 是否强制以3-index切片限制容量防止跨条带写越界, dst 栈上视图存储槽
// 返回: *Image 页面或水平条带视图
func (d *Document) pageStripeView(y, h int32, strictCap bool, dst *Image) *Image {
	if !strictCap && y == 0 && h == d.page.height {
		return d.page
	}
	stride := int(d.page.stride)
	start := int(y) * stride
	end := int(y+h) * stride
	var data []byte
	if !strictCap && y+h == d.page.height {
		data = d.page.data[start:end]
	} else {
		data = d.page.data[start:end:end]
	}
	*dst = Image{
		width:  d.page.width,
		height: h,
		stride: d.page.stride,
		data:   data,
	}
	return dst
}

// acquireDirectTarget 检查立即区域是否可零拷贝原地解码到页面全宽水平条带视图或并发条带视图
// 入参: ri 区域信息, regionDefPixel 区域默认像素值
// 返回: *Image 直写目标视图, bool 是否启用直写, bool 解码前是否需预填充, error 扩展页面错误
func (d *Document) acquireDirectTarget(ri *RegionInfo, regionDefPixel bool) (*Image, bool, bool, error) {
	if d.regionOut != nil {
		if v := d.regionOut.directView; v != nil && v.width == ri.Width && v.height == ri.Height {
			needFill := d.regionOut.directDirty || d.regionOut.directInitPixel != regionDefPixel
			d.regionOut.usedDirect = true
			return v, true, needFill, nil
		}
		return nil, false, false, nil
	}
	if d.colorPage != nil || ri.Flags&0x08 != 0 || d.page == nil || len(d.pageInfoList) == 0 {
		return nil, false, false, nil
	}
	if ri.X != 0 || ri.Width != d.page.Width() || ri.Y < 0 || ri.Height <= 0 || int64(ri.Y)+int64(ri.Height) > math.MaxInt32 {
		return nil, false, false, nil
	}
	pi := d.pageInfoList[len(d.pageInfoList)-1]
	if pi.Height != 0xFFFFFFFF && int64(ri.Y)+int64(ri.Height) > int64(d.page.Height()) {
		return nil, false, false, nil
	}
	allowed, needFill := canDirectDecodeOp(composeOpFromRegionFlags(ri.Flags), pi.DefaultPixelValue, regionDefPixel, d.pageRegionClean(ri.Y, ri.Height))
	if !allowed {
		return nil, false, false, nil
	}
	if pi.Height == 0xFFFFFFFF && int64(ri.Y)+int64(ri.Height) > int64(d.page.Height()) {
		if err := d.expandPageForRegion(ri); err != nil {
			return nil, false, false, err
		}
	}
	return d.pageStripeView(ri.Y, ri.Height, false, &d.pageView), true, needFill, nil
}

// expandPageForRegion 根据区域扩展页面
// 入参: ri 区域信息
// 返回: error 错误信息
func (d *Document) expandPageForRegion(ri *RegionInfo) error {
	if d.page == nil || len(d.pageInfoList) == 0 {
		return nil
	}
	pi := d.pageInfoList[len(d.pageInfoList)-1]
	if pi.Height != 0xFFFFFFFF {
		return nil
	}
	newHeight := int64(ri.Y) + int64(ri.Height)
	if newHeight <= int64(d.page.Height()) {
		return nil
	}
	if newHeight > math.MaxInt32 {
		return errors.New("expanded page height overflow")
	}
	h32 := int32(newHeight)
	d.page.Expand(h32, pi.DefaultPixelValue)
	if d.page.Height() < h32 {
		return errors.New("failed to expand page")
	}
	if d.colorPage != nil && int(h32) > d.colorPage.Rect.Dy() {
		grown := expandColorImage(d.colorPage, d.page.Width(), h32)
		if grown == nil {
			return errors.New("failed to expand color page")
		}
		d.colorPage = grown
	}
	return nil
}

// GetHuffmanTable 创建标准霍夫曼表
// 与NewStandardTable相同，不查询文档中的自定义表
// 入参: idx 标准表索引，范围为1至15
// 返回: *HuffmanTable 霍夫曼表
func (d *Document) GetHuffmanTable(idx int) *HuffmanTable {
	return NewStandardTable(idx)
}

// DecodeSymbolIDHuffmanTable 解码符号ID霍夫曼表
// 推进文档位流，解码失败时返回nil
// 入参: SBNUMSYMS 符号数
// 返回: []HuffmanCode 霍夫曼编码切片
func (d *Document) DecodeSymbolIDHuffmanTable(SBNUMSYMS uint32) []HuffmanCode {
	codes, _ := d.decodeSymbolIDHuffmanTable(SBNUMSYMS, false)
	return codes
}

// decodeSymbolIDHuffmanTable 在上下文约束内解码符号ID及可选的游程前缀
// 入参: SBNUMSYMS 符号数, includeRunCode 是否保留游程前缀
// 返回: []HuffmanCode 霍夫曼编码切片, error 取消错误
func (d *Document) decodeSymbolIDHuffmanTable(SBNUMSYMS uint32, includeRunCode bool) ([]HuffmanCode, error) {
	if err := checkContext(d.ctx); err != nil {
		return nil, err
	}
	if uint64(SBNUMSYMS) > uint64(math.MaxInt)/20 {
		return nil, nil
	}
	kRunCodesSize := 35
	huffmanCodes := make([]HuffmanCode, kRunCodesSize)
	for i := 0; i < kRunCodesSize; i++ {
		val, err := d.stream.ReadNBits(4)
		if err != nil {
			return nil, nil
		}
		huffmanCodes[i].Codelen = int32(val)
	}
	runDecoder, err := newHuffmanCodeIndex(huffmanCodes)
	if err != nil {
		return nil, nil
	}
	SBSYMCODES := make([]HuffmanCode, int(SBNUMSYMS))
	var i uint32
	for steps := 0; i < SBNUMSYMS; steps++ {
		if steps&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return nil, err
			}
		}
		j, err := runDecoder.Decode(d.stream)
		if err != nil {
			return nil, nil
		}
		runcode := int32(j)
		var run uint32
		if runcode < 32 {
			SBSYMCODES[i].Codelen = runcode
			if includeRunCode {
				SBSYMCODES[i].Codelen += huffmanCodes[j].Codelen
			}
			run = 0
		} else if runcode == 32 {
			val, err := d.stream.ReadNBits(2)
			if err != nil {
				return nil, nil
			}
			run = val + 3
		} else if runcode == 33 {
			val, err := d.stream.ReadNBits(3)
			if err != nil {
				return nil, nil
			}
			run = val + 3
		} else if runcode == 34 {
			val, err := d.stream.ReadNBits(7)
			if err != nil {
				return nil, nil
			}
			run = val + 11
		}
		if run > 0 {
			if run > SBNUMSYMS-i {
				return nil, nil
			}
			var prevLen int32
			if runcode == 32 && i > 0 {
				prevLen = SBSYMCODES[i-1].Codelen
			}
			for k := uint32(0); k < run; k++ {
				SBSYMCODES[i+k].Codelen = prevLen
			}
			i += run
		} else {
			i++
		}
	}
	if err := checkContext(d.ctx); err != nil {
		return nil, err
	}
	if err := HuffmanAssignCode(SBSYMCODES); err != nil {
		return nil, nil
	}
	return SBSYMCODES, nil
}

// parseTextRegion 解析文本区域段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseTextRegion(segment *Segment) Result {
	start := *d.stream
	result := d.parseTextRegionData(segment, false)
	if result != ResultFailure || checkContext(d.ctx) != nil || start.GetByteLeft() < 19 ||
		readUint16(start.data[start.GetOffset()+17:], start.littleEndian)&1 == 0 {
		return result
	}
	if d.regionOut != nil && d.regionOut.img != nil {
		releasePooledImage(d.regionOut.img)
		d.regionOut.img = nil
	}
	d.err = nil
	*d.stream = start
	return d.parseTextRegionData(segment, true)
}

// parseTextRegionData 解析文本区域数据
// 入参: segment 段, includeRunCode 是否保留游程前缀
// 返回: Result 解析结果
func (d *Document) parseTextRegionData(segment *Segment, includeRunCode bool) Result {
	refNumbers := segment.ReferredToSegmentNumbers
	implicit := false
	if len(refNumbers) == 0 {
		if ref := d.findImplicitSymbolDict(segment.PageAssociation); ref != nil {
			refNumbers = []uint32{ref.Number}
			implicit = true
		}
	}
	var ri RegionInfo
	if d.ParseRegionInfo(&ri) != ResultSuccess {
		return ResultFailure
	}
	var flags uint16
	if val, err := d.stream.ReadShortInteger(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	pTRD := NewTRDProc()
	pTRD.ctx = d.ctx
	pTRD.implicitRefinement = implicit
	pTRD.SBW = uint32(ri.Width)
	pTRD.SBH = uint32(ri.Height)
	pTRD.SBHUFF = (flags & 0x0001) != 0
	pTRD.SBREFINE = ((flags >> 1) & 0x0001) != 0
	dwTemp := (flags >> 2) & 0x0003
	pTRD.SBSTRIPS = 1 << dwTemp
	pTRD.REFCORNER = JBig2Corner((flags >> 4) & 0x0003)
	pTRD.TRANSPOSED = ((flags >> 6) & 0x0001) != 0
	pTRD.SBCOMBOP = ComposeOp((flags >> 7) & 0x0003)
	pTRD.SBDEFPIXEL = ((flags >> 9) & 0x0001) != 0
	pTRD.SBDSOFFSET = int8((flags >> 10) & 0x001F)
	if pTRD.SBDSOFFSET >= 0x10 {
		pTRD.SBDSOFFSET = pTRD.SBDSOFFSET - 0x20
	}
	pTRD.SBRTEMPLATE = ((flags >> 15) & 0x0001) != 0
	var huffFlags uint16
	if pTRD.SBHUFF {
		if val, err := d.stream.ReadShortInteger(); err != nil {
			return ResultFailure
		} else {
			huffFlags = val
		}
	}
	if pTRD.SBREFINE && !pTRD.SBRTEMPLATE {
		for i := 0; i < 4; i++ {
			if val, err := d.stream.Read1Byte(); err != nil {
				return ResultFailure
			} else {
				pTRD.SBRAT[i] = int8(val)
			}
		}
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pTRD.SBNUMINSTANCES = val
	}
	referenceColors := false
	if ri.Flags&0x08 != 0 {
		data := d.stream.data
		if segment.DataLength == 0xFFFFFFFF || d.stream.GetByteLeft() < 10 {
			return ResultFailure
		}
		size := readUint32(data[len(data)-4:], d.stream.littleEndian)
		if size < 10 || size > d.stream.GetByteLeft() {
			return ResultFailure
		}
		palette, err := d.getColorPalette(segment)
		if err != nil {
			return d.fail(err)
		}
		start := len(data) - int(size)
		stream := NewBitStream(data[start:len(data)-4], 0)
		stream.SetLittleEndian(d.stream.littleEndian)
		pTRD.colorRuns, referenceColors, err = decodeColorRuns(d.ctx, stream, pTRD.SBNUMINSTANCES, palette, implicit)
		if err != nil {
			return d.fail(err)
		}
		pTRD.colorImage = newColorImage(ri.Width, ri.Height)
		if pTRD.colorImage == nil {
			return ResultFailure
		}
		d.stream.data = data[:start]
		defer func() { d.stream.data = data }()
	}
	var totalSyms64 uint64
	var singleDict *SymbolDict
	dictCount := 0
	for idx, refNum := range refNumbers {
		if idx&63 == 0 {
			if err := checkContext(d.ctx); err != nil {
				return d.fail(err)
			}
		}
		seg := d.FindSegmentByNumber(refNum)
		if seg == nil {
			return ResultFailure
		}
		if seg.Flags.Type == 0 && seg.SymbolDict != nil {
			add := uint64(seg.SymbolDict.NumImages())
			if add > math.MaxUint32-totalSyms64 {
				return ResultFailure
			}
			totalSyms64 += add
			singleDict = seg.SymbolDict
			dictCount++
		}
	}
	pTRD.SBNUMSYMS = uint32(totalSyms64)
	if dictCount == 1 {
		pTRD.SBSYMS = singleDict.Images
	} else if totalSyms64 > 0 {
		if totalSyms64 > uint64(math.MaxInt)/8 {
			return ResultFailure
		}
		SBSYMS := make([]*Image, int(totalSyms64))
		pos := 0
		for idx, refNum := range refNumbers {
			if idx&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return d.fail(err)
				}
			}
			seg := d.FindSegmentByNumber(refNum)
			if seg != nil && seg.Flags.Type == 0 && seg.SymbolDict != nil {
				pos += copy(SBSYMS[pos:], seg.SymbolDict.Images)
			}
		}
		pTRD.SBSYMS = SBSYMS
	}
	if pTRD.SBHUFF {
		encodedTable, err := d.decodeSymbolIDHuffmanTable(pTRD.SBNUMSYMS, includeRunCode)
		if err != nil {
			return d.fail(err)
		}
		if encodedTable == nil {
			return ResultFailure
		}
		d.stream.AlignByte()
		pTRD.SBSYMCODES = encodedTable
	} else {
		pTRD.SBSYMCODELEN = ceilLog2(pTRD.SBNUMSYMS)
	}
	if pTRD.SBHUFF {
		cSBHUFFFS := huffFlags & 0x0003
		cSBHUFFDS := (huffFlags >> 2) & 0x0003
		cSBHUFFDT := (huffFlags >> 4) & 0x0003
		cSBHUFFRDW := (huffFlags >> 6) & 0x0003
		cSBHUFFRDH := (huffFlags >> 8) & 0x0003
		cSBHUFFRDX := (huffFlags >> 10) & 0x0003
		cSBHUFFRDY := (huffFlags >> 12) & 0x0003
		cSBHUFFRSIZE := (huffFlags >> 14) & 0x0001
		if !pTRD.SBREFINE {
			cSBHUFFRDW = 0
			cSBHUFFRDH = 0
			cSBHUFFRDX = 0
			cSBHUFFRDY = 0
			cSBHUFFRSIZE = 0
		}
		if cSBHUFFFS == 2 || cSBHUFFRDW == 2 || cSBHUFFRDH == 2 || cSBHUFFRDX == 2 || cSBHUFFRDY == 2 {
			return ResultFailure
		}
		tableIdx := 0
		var tableSegments []*Segment
		for _, refNum := range refNumbers {
			seg := d.FindSegmentByNumber(refNum)
			if seg != nil && seg.Flags.Type == 53 {
				tableSegments = append(tableSegments, seg)
			}
		}
		getUserTable := func() *HuffmanTable {
			if tableIdx < len(tableSegments) {
				t := tableSegments[tableIdx].HuffmanTable
				tableIdx++
				return t
			}
			return nil
		}
		if cSBHUFFFS == 0 {
			pTRD.SBHUFFFS = standardTable(6)
		} else if cSBHUFFFS == 1 {
			pTRD.SBHUFFFS = standardTable(7)
		} else {
			pTRD.SBHUFFFS = getUserTable()
		}
		if cSBHUFFDS == 0 {
			pTRD.SBHUFFDS = standardTable(8)
		} else if cSBHUFFDS == 1 {
			pTRD.SBHUFFDS = standardTable(9)
		} else if cSBHUFFDS == 2 {
			pTRD.SBHUFFDS = standardTable(10)
		} else {
			pTRD.SBHUFFDS = getUserTable()
		}
		if cSBHUFFDT == 0 {
			pTRD.SBHUFFDT = standardTable(11)
		} else if cSBHUFFDT == 1 {
			pTRD.SBHUFFDT = standardTable(12)
		} else if cSBHUFFDT == 2 {
			pTRD.SBHUFFDT = standardTable(13)
		} else {
			pTRD.SBHUFFDT = getUserTable()
		}
		if cSBHUFFRDW == 0 {
			pTRD.SBHUFFRDW = standardTable(14)
		} else if cSBHUFFRDW == 1 {
			pTRD.SBHUFFRDW = standardTable(15)
		} else {
			pTRD.SBHUFFRDW = getUserTable()
		}
		if cSBHUFFRDH == 0 {
			pTRD.SBHUFFRDH = standardTable(14)
		} else if cSBHUFFRDH == 1 {
			pTRD.SBHUFFRDH = standardTable(15)
		} else {
			pTRD.SBHUFFRDH = getUserTable()
		}
		if cSBHUFFRDX == 0 {
			pTRD.SBHUFFRDX = standardTable(14)
		} else if cSBHUFFRDX == 1 {
			pTRD.SBHUFFRDX = standardTable(15)
		} else {
			pTRD.SBHUFFRDX = getUserTable()
		}
		if cSBHUFFRDY == 0 {
			pTRD.SBHUFFRDY = standardTable(14)
		} else if cSBHUFFRDY == 1 {
			pTRD.SBHUFFRDY = standardTable(15)
		} else {
			pTRD.SBHUFFRDY = getUserTable()
		}
		if cSBHUFFRSIZE == 0 {
			pTRD.SBHUFFRSIZE = standardTable(1)
		} else {
			pTRD.SBHUFFRSIZE = getUserTable()
		}
		if pTRD.SBHUFFFS == nil || pTRD.SBHUFFDS == nil || pTRD.SBHUFFDT == nil ||
			pTRD.SBHUFFRDW == nil || pTRD.SBHUFFRDH == nil || pTRD.SBHUFFRDX == nil ||
			pTRD.SBHUFFRDY == nil || pTRD.SBHUFFRSIZE == nil {
			return ResultFailure
		}
	}
	var grContexts []ArithCtx
	if pTRD.SBREFINE {
		size := 8192
		if pTRD.SBRTEMPLATE {
			size = 1024
		}
		var grPooled any
		grContexts, grPooled = acquireArithCtx(size)
		defer releaseArithCtx(grPooled)
	}
	segment.ResultType = JBig2ImagePointer
	immediate := segment.Flags.Type != 4
	var directToPage, needFill bool
	var target *Image
	if immediate {
		var err error
		target, directToPage, needFill, err = d.acquireDirectTarget(&ri, pTRD.SBDEFPIXEL)
		if err != nil {
			return d.fail(err)
		}
		if directToPage {
			if needFill || includeRunCode {
				target.Fill(pTRD.SBDEFPIXEL)
			}
		} else {
			tmp := acquirePooledImage(ri.Width, ri.Height)
			if tmp == nil {
				return ResultFailure
			}
			if d.regionOut != nil {
				d.regionOut.img = tmp
			} else {
				defer releasePooledImage(tmp)
			}
			if pTRD.SBDEFPIXEL {
				tmp.Fill(true)
			}
			target = tmp
		}
	}
	var img *Image
	var err error
	if pTRD.SBHUFF {
		img, err = pTRD.decodeHuffmanInto(d.stream, grContexts, target)
		if err == nil {
			d.stream.AlignByte()
		}
	} else {
		var arithDecoder ArithDecoder
		arithDecoder.reset(d.stream)
		img, err = pTRD.decodeArithInto(&arithDecoder, grContexts, nil, target)
		arithDecoder.syncStream()
		if err == nil {
			d.stream.AlignByte()
			d.stream.AddOffset(2)
		}
	}
	if err != nil || img == nil {
		return d.fail(err)
	}
	if immediate && d.regionOut != nil {
		d.regionOut.ri = ri
		if directToPage {
			d.regionOut.img = nil
		} else {
			d.regionOut.img = img
		}
		return ResultSuccess
	}
	d.referenceColors = d.referenceColors || referenceColors
	if immediate {
		if !directToPage {
			if err := d.expandPageForRegion(&ri); err != nil {
				return d.fail(err)
			}
			if d.colorPage == nil {
				d.page.ComposeFrom(ri.X, ri.Y, img, composeOpFromRegionFlags(ri.Flags))
			} else {
				segment.Image = img
				segment.colorImage = pTRD.colorImage
				res := d.composeColorRegion(segment, &ri)
				segment.Image = nil
				segment.colorImage = nil
				if res != ResultSuccess {
					return res
				}
			}
		}
		d.recordPageDirty(ri.Y, ri.Height)
		return ResultSuccess
	}
	segment.Image = img
	segment.colorImage = pTRD.colorImage
	return ResultSuccess
}

// parsePatternDict 解析模式字典段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parsePatternDict(segment *Segment) Result {
	var flags byte
	pPDD := NewPDDProc()
	pPDD.ctx = d.ctx
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		pPDD.HDPW = val
	}
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		pPDD.HDPH = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pPDD.GRAYMAX = val
	}
	pPDD.HDMMR = (flags & 0x01) != 0
	pPDD.HDTEMPLATE = (flags >> 1) & 0x03
	segment.ResultType = JBig2PatternDictPointer
	var err error
	if pPDD.HDMMR {
		segment.PatternDict, err = pPDD.DecodeMMR(d.stream)
		if err != nil {
			return d.fail(err)
		}
		d.stream.AlignByte()
	} else {
		gbContexts, gbPooled := acquireArithCtx(GetHuffContextSize(pPDD.HDTEMPLATE))
		defer releaseArithCtx(gbPooled)
		var arithDecoder ArithDecoder
		arithDecoder.reset(d.stream)
		segment.PatternDict, err = pPDD.DecodeArith(&arithDecoder, gbContexts)
		arithDecoder.syncStream()
		if err != nil {
			return d.fail(err)
		}
		d.stream.AlignByte()
		d.stream.AddOffset(2)
	}
	return ResultSuccess
}

// parseHalftoneRegion 解析半色调区域段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseHalftoneRegion(segment *Segment) Result {
	var ri RegionInfo
	var flags byte
	pHRD := NewHTRDProc()
	pHRD.ctx = d.ctx
	if d.ParseRegionInfo(&ri) != ResultSuccess {
		return ResultFailure
	}
	if ri.Flags&0x08 != 0 {
		return ResultFailure
	}
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pHRD.HGW = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pHRD.HGH = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pHRD.HGX = int32(val)
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pHRD.HGY = int32(val)
	}
	if val, err := d.stream.ReadShortInteger(); err != nil {
		return ResultFailure
	} else {
		pHRD.HRX = uint16(val)
	}
	if val, err := d.stream.ReadShortInteger(); err != nil {
		return ResultFailure
	} else {
		pHRD.HRY = uint16(val)
	}
	pHRD.HBW = uint32(ri.Width)
	pHRD.HBH = uint32(ri.Height)
	pHRD.HMMR = (flags & 0x01) != 0
	pHRD.HTEMPLATE = (flags >> 1) & 0x03
	pHRD.HENABLESKIP = ((flags >> 3) & 0x01) != 0
	pHRD.HCOMBOP = ComposeOp((flags >> 4) & 0x07)
	pHRD.HDEFPIXEL = ((flags >> 7) & 0x01) != 0
	if segment.ReferredToSegmentCount != 1 {
		return ResultFailure
	}
	seg := d.FindSegmentByNumber(segment.ReferredToSegmentNumbers[0])
	if seg == nil || seg.Flags.Type != 16 || seg.PatternDict == nil {
		return ResultFailure
	}
	pPatternDict := seg.PatternDict
	if pPatternDict.NUMPATS == 0 {
		return ResultFailure
	}
	pHRD.HNUMPATS = pPatternDict.NUMPATS
	pHRD.HPATS = pPatternDict.HDPATS
	pHRD.HPW = uint8(pPatternDict.HDPATS[0].Width())
	pHRD.HPH = uint8(pPatternDict.HDPATS[0].Height())
	segment.ResultType = JBig2ImagePointer
	immediate := segment.Flags.Type != 20
	var directToPage, needFill bool
	var target *Image
	if immediate {
		var err error
		target, directToPage, needFill, err = d.acquireDirectTarget(&ri, pHRD.HDEFPIXEL)
		if err != nil {
			return d.fail(err)
		}
		if directToPage {
			if needFill {
				target.Fill(pHRD.HDEFPIXEL)
			}
		} else {
			tmp := acquirePooledImage(ri.Width, ri.Height)
			if tmp == nil {
				return ResultFailure
			}
			if d.regionOut != nil {
				d.regionOut.img = tmp
			} else {
				defer releasePooledImage(tmp)
			}
			if pHRD.HDEFPIXEL {
				tmp.Fill(true)
			}
			target = tmp
		}
	}
	var img *Image
	var err error
	if pHRD.HMMR {
		d.stream.AlignByte()
		img, err = pHRD.decodeMMRInto(d.stream, target)
		if err != nil {
			return d.fail(err)
		}
		d.stream.AlignByte()
	} else {
		size := GetHuffContextSize(pHRD.HTEMPLATE)
		gbContexts, gbPooled := acquireArithCtx(size)
		defer releaseArithCtx(gbPooled)
		var arithDecoder ArithDecoder
		arithDecoder.reset(d.stream)
		img, err = pHRD.decodeArithInto(&arithDecoder, gbContexts, target)
		arithDecoder.syncStream()
		if err != nil {
			return d.fail(err)
		}
		d.stream.AlignByte()
		d.stream.AddOffset(2)
	}
	if immediate {
		if d.regionOut != nil {
			d.regionOut.ri = ri
			if directToPage {
				d.regionOut.img = nil
			} else {
				d.regionOut.img = img
			}
			return ResultSuccess
		}
		if !directToPage {
			if err := d.expandPageForRegion(&ri); err != nil {
				return d.fail(err)
			}
			if d.colorPage == nil {
				d.page.ComposeFrom(ri.X, ri.Y, img, composeOpFromRegionFlags(ri.Flags))
			} else {
				segment.Image = img
				res := d.composeColorRegion(segment, &ri)
				segment.Image = nil
				if res != ResultSuccess {
					return res
				}
			}
		}
		d.recordPageDirty(ri.Y, ri.Height)
		return ResultSuccess
	}
	segment.Image = img
	return ResultSuccess
}

// parseGenericRegion 解析通用区域段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseGenericRegion(segment *Segment) Result {
	var ri RegionInfo
	var flags byte
	if d.ParseRegionInfo(&ri) != ResultSuccess {
		return ResultFailure
	}
	var foreground color.NRGBA64
	if ri.Flags&0x08 != 0 {
		data := d.stream.data
		if segment.DataLength == 0xFFFFFFFF || d.stream.GetByteLeft() < 4 {
			return ResultFailure
		}
		palette, err := d.getColorPalette(segment)
		if err != nil {
			return d.fail(err)
		}
		id := readUint32(data[len(data)-4:], d.stream.littleEndian)
		if uint64(id) >= uint64(len(palette)) {
			return ResultFailure
		}
		foreground = palette[id]
		d.stream.data = data[:len(data)-4]
		defer func() { d.stream.data = data }()
	}
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	pGRD := NewGRDProc()
	pGRD.ctx = d.ctx
	pGRD.GBW = uint32(ri.Width)
	pGRD.GBH = uint32(ri.Height)
	pGRD.MMR = (flags & 0x01) != 0
	pGRD.GBTEMPLATE = (flags >> 1) & 0x03
	pGRD.TPGDON = ((flags >> 3) & 0x01) != 0
	pGRD.EXTTEMPLATE = (flags & 0x10) != 0
	if !pGRD.MMR {
		if pGRD.GBTEMPLATE == 0 {
			for i := 0; i < 8; i++ {
				if val, err := d.stream.Read1Byte(); err != nil {
					return ResultFailure
				} else {
					pGRD.GBAT[i] = int32(int8(val))
				}
			}
			if pGRD.EXTTEMPLATE {
				for i := range pGRD.GBATEXT {
					if val, err := d.stream.Read1Byte(); err != nil {
						return ResultFailure
					} else {
						pGRD.GBATEXT[i] = int32(int8(val))
					}
				}
			}
		} else {
			for i := 0; i < 2; i++ {
				if val, err := d.stream.Read1Byte(); err != nil {
					return ResultFailure
				} else {
					pGRD.GBAT[i] = int32(int8(val))
				}
			}
		}
	}
	pGRD.USESKIP = false
	segment.ResultType = JBig2ImagePointer
	immediate := segment.Flags.Type != 36
	var direct, needClear bool
	var target *Image
	if immediate {
		if pGRD.GBW > math.MaxInt32 || pGRD.GBH > math.MaxInt32 {
			return ResultFailure
		}
		var err error
		target, direct, needClear, err = d.acquireDirectTarget(&ri, false)
		if err != nil {
			return d.fail(err)
		}
		if direct {
			if needClear {
				target.Fill(false)
			}
		} else {
			tmp := acquirePooledImage(ri.Width, ri.Height)
			if tmp == nil {
				return ResultFailure
			}
			if d.regionOut != nil {
				d.regionOut.img = tmp
			} else {
				defer releasePooledImage(tmp)
			}
			target = tmp
		}
	}
	var img *Image
	if pGRD.MMR {
		if target != nil {
			if pGRD.decodeMMRClean(target, d.stream) != JBig2SegmentParseComplete {
				return d.fail(pGRD.err)
			}
			img = target
		} else {
			if pGRD.StartDecodeMMR(&img, d.stream) != JBig2SegmentParseComplete {
				return d.fail(pGRD.err)
			}
		}
	} else {
		size := GetHuffContextSize(pGRD.GBTEMPLATE)
		gbContexts, gbPooled := acquireArithCtx(size)
		defer releaseArithCtx(gbPooled)
		var arithDecoder ArithDecoder
		arithDecoder.reset(d.stream)
		var err error
		if target != nil {
			img, err = pGRD.decodeArithClean(&arithDecoder, gbContexts, target)
		} else {
			img, err = pGRD.decodeArithInto(&arithDecoder, gbContexts, nil)
		}
		arithDecoder.syncStream()
		if err != nil {
			return d.fail(err)
		}
		if segment.DataLength == 0xFFFFFFFF {
			advancePastArithTerminator(d.stream)
		} else {
			d.stream.AlignByte()
			d.stream.AddOffset(2)
		}
	}
	var colorImg *image.NRGBA64
	if ri.Flags&0x08 != 0 {
		colorImg = newColorImage(ri.Width, ri.Height)
		if colorImg == nil {
			return ResultFailure
		}
		paintColorMask(colorImg, img, 0, 0, foreground)
	}
	if immediate {
		if d.regionOut != nil {
			d.regionOut.ri = ri
			if direct {
				d.regionOut.img = nil
			} else {
				d.regionOut.img = img
				d.regionOut.rect = pGRD.GetReplaceRect()
				d.regionOut.hasRect = true
			}
			return ResultSuccess
		}
		if !direct {
			if err := d.expandPageForRegion(&ri); err != nil {
				return d.fail(err)
			}
			if d.colorPage == nil {
				rect := pGRD.GetReplaceRect()
				d.page.ComposeFrom(ri.X+rect.Left, ri.Y+rect.Top, img, composeOpFromRegionFlags(ri.Flags))
			} else {
				segment.Image = img
				segment.colorImage = colorImg
				res := d.composeColorRegion(segment, &ri)
				segment.Image = nil
				segment.colorImage = nil
				if res != ResultSuccess {
					return res
				}
			}
		}
		d.recordPageDirty(ri.Y, ri.Height)
		return ResultSuccess
	}
	segment.Image = img
	segment.colorImage = colorImg
	return ResultSuccess
}

// parseGenericRefinementRegion 解析通用细化区域段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseGenericRefinementRegion(segment *Segment) Result {
	var ri RegionInfo
	var flags byte
	if d.ParseRegionInfo(&ri) != ResultSuccess {
		return ResultFailure
	}
	if d.colorPage != nil {
		return ResultFailure
	}
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	pGRRD := NewGRRDProc()
	pGRRD.ctx = d.ctx
	pGRRD.GRW = uint32(ri.Width)
	pGRRD.GRH = uint32(ri.Height)
	pGRRD.GRTEMPLATE = (flags & 0x01) != 0
	pGRRD.TPGRON = ((flags >> 1) & 0x01) != 0
	if !pGRRD.GRTEMPLATE {
		for i := 0; i < 4; i++ {
			if val, err := d.stream.Read1Byte(); err != nil {
				return ResultFailure
			} else {
				pGRRD.GRAT[i] = int8(val)
			}
		}
	}
	var pageSubImage *Image
	if segment.ReferredToSegmentCount > 0 {
		var pSeg *Segment
		for _, refNum := range segment.ReferredToSegmentNumbers {
			pSeg = d.FindSegmentByNumber(refNum)
			if pSeg == nil {
				return ResultFailure
			}
			if pSeg.Flags.Type == 4 || pSeg.Flags.Type == 20 || pSeg.Flags.Type == 36 || pSeg.Flags.Type == 40 {
				break
			}
		}
		if pSeg != nil && pSeg.Image != nil {
			pGRRD.GRREFERENCE = pSeg.Image
		} else {
			return ResultFailure
		}
	} else if ri.Width > 0 && ri.Height > 0 && pGRRD.GRW <= math.MaxInt32 && pGRRD.GRH <= math.MaxInt32 {
		pageSubImage = acquirePooledImage(ri.Width, ri.Height)
		if pageSubImage != nil {
			defer releasePooledImage(pageSubImage)
			d.page.ComposeTo(pageSubImage, -ri.X, -ri.Y, ComposeReplace)
		}
		pGRRD.GRREFERENCE = pageSubImage
	}
	pGRRD.GRREFERENCEDX = 0
	pGRRD.GRREFERENCEDY = 0
	size := 8192
	if pGRRD.GRTEMPLATE {
		size = 1024
	}
	grContexts, grPooled := acquireArithCtx(size)
	defer releaseArithCtx(grPooled)
	var arithDecoder ArithDecoder
	arithDecoder.reset(d.stream)
	segment.ResultType = JBig2ImagePointer
	immediate := segment.Flags.Type != 40
	var directToPage, needClear bool
	var img *Image
	var err error
	if immediate {
		if pGRRD.GRW > math.MaxInt32 || pGRRD.GRH > math.MaxInt32 {
			return ResultFailure
		}
		var target *Image
		target, directToPage, needClear, err = d.acquireDirectTarget(&ri, false)
		if err != nil {
			return d.fail(err)
		}
		if directToPage {
			if needClear {
				target.Fill(false)
			}
		} else {
			tmp := acquirePooledImage(ri.Width, ri.Height)
			if tmp == nil {
				return ResultFailure
			}
			if d.regionOut != nil {
				d.regionOut.img = tmp
			} else {
				defer releasePooledImage(tmp)
			}
			target = tmp
		}
		img, err = pGRRD.decodeIntoClean(&arithDecoder, grContexts, target)
	} else {
		img, err = pGRRD.Decode(&arithDecoder, grContexts)
	}
	arithDecoder.syncStream()
	if err != nil {
		return d.fail(err)
	}
	d.stream.AlignByte()
	d.stream.AddOffset(2)
	if immediate {
		if d.regionOut != nil {
			d.regionOut.ri = ri
			if directToPage {
				d.regionOut.img = nil
			} else {
				d.regionOut.img = img
			}
			return ResultSuccess
		}
		if !directToPage {
			if err := d.expandPageForRegion(&ri); err != nil {
				return d.fail(err)
			}
			d.page.ComposeFrom(ri.X, ri.Y, img, composeOpFromRegionFlags(ri.Flags))
		}
		d.recordPageDirty(ri.Y, ri.Height)
		return ResultSuccess
	}
	segment.Image = img
	return ResultSuccess
}

// parsePageInfo 解析页面信息段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parsePageInfo(segment *Segment) Result {
	pi := &PageInfo{}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pi.Width = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pi.Height = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pi.ResolutionX = val
	}
	if val, err := d.stream.ReadInteger(); err != nil {
		return ResultFailure
	} else {
		pi.ResolutionY = val
	}
	var flags byte
	if val, err := d.stream.Read1Byte(); err != nil {
		return ResultFailure
	} else {
		flags = val
	}
	var striping uint16
	if val, err := d.stream.ReadShortInteger(); err != nil {
		return ResultFailure
	} else {
		striping = val
	}
	pi.DefaultPixelValue = (flags&4) != 0 && (flags&0x80) == 0
	pi.IsStriped = (striping & 0x8000) != 0
	pi.MaxStripeSize = striping & 0x7FFF
	if pi.Width == 0 || pi.Width > math.MaxInt32 {
		return ResultFailure
	}
	height := pi.Height
	if height == 0xFFFFFFFF {
		height = uint32(pi.MaxStripeSize)
	} else if height == 0 || height > math.MaxInt32 {
		return ResultFailure
	}
	d.releasePageBitmap()
	if height == 0 {
		w := int32(pi.Width)
		d.page = &Image{
			width:  w,
			height: 0,
			stride: int32((int64(w) + 7) >> 3),
		}
		d.colorPage = nil
		d.referenceColors = false
		if flags&0x80 != 0 {
			d.colorPage = newZeroHeightColorImage(w)
			if d.colorPage == nil {
				return ResultFailure
			}
		}
	} else {
		if d.retainPage && flags&0x80 == 0 {
			d.page = NewImage(int32(pi.Width), int32(height))
			d.pagePooled = false
		} else {
			d.page = acquirePooledImage(int32(pi.Width), int32(height))
			d.pagePooled = true
		}
		if d.page == nil {
			d.pagePooled = false
			return ResultFailure
		}
		d.colorPage = nil
		d.referenceColors = false
		if flags&0x80 != 0 {
			d.colorPage = newColorImage(int32(pi.Width), int32(height))
			if d.colorPage == nil {
				return ResultFailure
			}
		}
		if pi.DefaultPixelValue {
			d.page.Fill(true)
		}
	}
	d.pageInfoList = append(d.pageInfoList, pi)
	d.currentPageAssoc = segment.PageAssociation
	d.inPage = true
	d.pageWritten = false
	d.pageDirtyMinY = 0
	d.pageDirtyMaxY = 0
	return ResultSuccess
}

// parseEndOfStripe 解析条带结束段
// 返回: Result 解析结果
func (d *Document) parseEndOfStripe() Result {
	if !d.inPage {
		return ResultFailure
	}
	line, err := d.stream.ReadInteger()
	if err != nil || line >= math.MaxInt32 {
		return ResultFailure
	}
	pi := d.pageInfoList[len(d.pageInfoList)-1]
	if pi.Height != 0xFFFFFFFF {
		return ResultSuccess
	}
	height := int32(line + 1)
	d.page.Expand(height, pi.DefaultPixelValue)
	if d.page.Height() < height {
		return ResultFailure
	}
	d.page.height = height
	d.page.data = d.page.data[:int(d.page.stride)*int(height)]
	if d.colorPage != nil {
		if int(height) > d.colorPage.Rect.Dy() {
			grown := expandColorImage(d.colorPage, d.page.Width(), height)
			if grown == nil {
				return ResultFailure
			}
			d.colorPage = grown
		} else {
			d.colorPage.Rect.Max.Y = int(height)
			d.colorPage.Pix = d.colorPage.Pix[:int(height)*d.colorPage.Stride]
		}
	}
	return ResultSuccess
}

// parseTable 解析自定义霍夫曼表段
// 入参: segment 段
// 返回: Result 解析结果
func (d *Document) parseTable(segment *Segment) Result {
	segment.ResultType = JBig2HuffmanTablePointer
	huff, err := newTableFromStreamContext(d.ctx, d.stream)
	if err != nil {
		return d.fail(err)
	}
	if !huff.IsOK() {
		return ResultFailure
	}
	segment.HuffmanTable = huff
	d.stream.AlignByte()
	return ResultSuccess
}

// ReleasePageSegments 释放页面段数据
// 移除指定页面的段并清空段中的解码结果，已取得的段引用也会受影响
// 入参: pageNumber 页面编号
func (d *Document) ReleasePageSegments(pageNumber uint32) {
	if d.Grouped {
		for idx := 0; idx < d.groupedIndex && idx < len(d.segmentList); idx++ {
			seg := d.segmentList[idx]
			if seg == nil || seg.released || seg.PageAssociation == 0 || seg.PageAssociation != pageNumber {
				continue
			}
			if d.groupedLastRef != nil {
				if lastIdx, ok := d.groupedLastRef[seg.Number]; ok && d.groupedIndex-1 < lastIdx {
					continue
				}
			}
			d.releaseSegmentData(seg)
			if d.segmentIndex != nil && d.segmentIndex[seg.Number] == seg {
				delete(d.segmentIndex, seg.Number)
			}
		}
		return
	}
	n := 0
	for _, seg := range d.segmentList {
		if seg.PageAssociation != pageNumber || (pageNumber != 0 && seg.Flags.DeferredNonRetain) {
			d.segmentList[n] = seg
			n++
		} else {
			d.releaseSegmentData(seg)
			if d.segmentIndex != nil && d.segmentIndex[seg.Number] == seg {
				delete(d.segmentIndex, seg.Number)
			}
		}
	}
	for i := n; i < len(d.segmentList); i++ {
		d.segmentList[i] = nil
	}
	d.segmentList = d.segmentList[:n]
}

// canParallelDecodeAll 检查文档是否处于可安全轻扫并并行解码全部页面的初始状态
// 返回: bool 是否满足并发前置条件
func (d *Document) canParallelDecodeAll() bool {
	return d != nil && d.stream != nil && d.knownPageCount != 1 && !d.inPage && d.pageIndex == 0 &&
		d.stream.GetOffset() == 0 && d.groupedIndex == 0 &&
		len(d.segmentList) == 0 && d.segment == nil
}

// scanMultiPagePlan 轻扫段头并切分无跨页非全局依赖的多页并发计划
// 遇到单页、未定长段、结构异常或跨页非全局依赖时返回nil以回退单线程顺序解码
// 返回: *multiPagePlan 多页计划, error Context取消或全局段解析错误
func (d *Document) scanMultiPagePlan() (*multiPagePlan, error) {
	if err := checkContext(d.ctx); err != nil {
		return nil, err
	}
	if !d.canParallelDecodeAll() {
		return nil, nil
	}
	if d.globalContext != nil && d.globalContext.stream != nil &&
		d.globalContext.stream.GetOffset() == 0 && d.globalContext.stream.GetByteLeft() > 0 &&
		len(d.globalContext.segmentList) == 0 {
		if err := d.parseGlobalSegments(); err != nil {
			return nil, err
		}
	}
	if d.stream.GetByteLeft() == 0 {
		return nil, nil
	}
	scanStream := NewBitStream(d.stream.data, 0)
	scanStream.SetLittleEndian(d.stream.littleEndian)
	scanDoc := &Document{
		stream:       scanStream,
		randomAccess: d.randomAccess,
		ctx:          d.ctx,
	}
	totalLen := uint32(len(d.stream.data))
	var entries []scannedSegment
	pageInfoCount := 0
	if d.Grouped {
		for scanStream.GetByteLeft() > 0 {
			if len(entries)&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return nil, err
				}
			}
			var seg Segment
			seg.State = JBig2SegmentHeaderUnparsed
			if scanDoc.ParseSegmentHeader(&seg) != ResultSuccess {
				if err := checkContext(d.ctx); err != nil {
					return nil, err
				}
				return nil, nil
			}
			if seg.Flags.Type == 51 {
				break
			}
			if seg.Flags.Type == 48 {
				pageInfoCount++
			}
			entries = append(entries, scannedSegment{seg: seg})
		}
		if pageInfoCount < 2 {
			return nil, nil
		}
		dataPos := scanStream.GetOffset()
		for i := range entries {
			dl := entries[i].seg.DataLength
			if dl == 0xFFFFFFFF || dl > totalLen-dataPos {
				return nil, nil
			}
			entries[i].dataOffset = dataPos
			dataPos += dl
		}
	} else {
		for scanStream.GetByteLeft() > 0 {
			if len(entries)&63 == 0 {
				if err := checkContext(d.ctx); err != nil {
					return nil, err
				}
			}
			var seg Segment
			seg.State = JBig2SegmentHeaderUnparsed
			if scanDoc.ParseSegmentHeader(&seg) != ResultSuccess {
				if err := checkContext(d.ctx); err != nil {
					return nil, err
				}
				return nil, nil
			}
			if seg.Flags.Type == 51 {
				break
			}
			dl := seg.DataLength
			dataOff := scanStream.GetOffset()
			if dl == 0xFFFFFFFF || dl > totalLen-dataOff {
				return nil, nil
			}
			if seg.Flags.Type == 48 {
				pageInfoCount++
			}
			entries = append(entries, scannedSegment{seg: seg, dataOffset: dataOff})
			scanStream.SetOffset(dataOff + dl)
		}
		if pageInfoCount < 2 {
			return nil, nil
		}
	}
	segOrder := make(map[uint32]int, len(entries))
	assocToPage := make(map[uint32]int, pageInfoCount)
	inPage := false
	curAssoc := uint32(0)
	pageCount := 0
	for i := range entries {
		seg := &entries[i].seg
		if d.globalContext != nil && d.globalContext.FindSegmentByNumber(seg.Number) != nil {
			return nil, nil
		}
		if _, dup := segOrder[seg.Number]; dup {
			return nil, nil
		}
		segOrder[seg.Number] = i
		segType := seg.Flags.Type
		assoc := seg.PageAssociation
		if segType == 48 {
			if inPage || assoc == 0 {
				return nil, nil
			}
			if _, dup := assocToPage[assoc]; dup {
				return nil, nil
			}
			assocToPage[assoc] = pageCount
			pageCount++
			inPage = true
			curAssoc = assoc
		} else if segType == 49 {
			if !inPage || seg.DataLength != 0 || len(seg.ReferredToSegmentNumbers) != 0 {
				return nil, nil
			}
			inPage = false
			curAssoc = 0
		} else if isPageRegionSegmentType(segType) {
			if !inPage || assoc == 0 || assoc != curAssoc {
				return nil, nil
			}
		}
	}
	if pageCount < 2 {
		return nil, nil
	}
	pages := make([][]scannedSegment, pageCount)
	pageEnded := make([]bool, pageCount)
	var globalSegs []scannedSegment
	segOwner := make(map[uint32]int, len(entries))
	deferredGlobal := make(map[uint32]bool)
	curPage := -1
	for i := range entries {
		entry := entries[i]
		seg := &entry.seg
		segType := seg.Flags.Type
		assoc := seg.PageAssociation
		if segType == 48 {
			curPage = assocToPage[assoc]
			segOwner[seg.Number] = curPage + 1
			pages[curPage] = append(pages[curPage], entry)
		} else if segType == 49 {
			segOwner[seg.Number] = curPage + 1
			pages[curPage] = append(pages[curPage], entry)
			pageEnded[curPage] = true
			curPage = -1
		} else if assoc == 0 {
			segOwner[seg.Number] = 0
			if seg.Flags.DeferredNonRetain {
				deferredGlobal[seg.Number] = true
			}
			globalSegs = append(globalSegs, entry)
		} else {
			p, ok := assocToPage[assoc]
			if !ok || pageEnded[p] {
				return nil, nil
			}
			segOwner[seg.Number] = p + 1
			pages[p] = append(pages[p], entry)
		}
	}
	for i := range entries {
		seg := &entries[i].seg
		owner := segOwner[seg.Number]
		for refIdx, refNum := range seg.ReferredToSegmentNumbers {
			if d.globalContext != nil && d.globalContext.FindSegmentByNumber(refNum) != nil {
				continue
			}
			refOwner, ok := segOwner[refNum]
			if !ok || segOrder[refNum] >= i {
				return nil, nil
			}
			if owner == 0 {
				if refOwner != 0 {
					return nil, nil
				}
			} else if refOwner != 0 && refOwner != owner {
				return nil, nil
			}
			if refOwner == 0 && deferredGlobal[refNum] && refIdx < len(seg.retainBits) && !seg.retainBits[refIdx] {
				return nil, nil
			}
		}
	}
	return &multiPagePlan{
		globalSegs: globalSegs,
		pages:      pages,
	}, nil
}

// predecodePlanGlobals 预解析文件内全局段并与已有外置全局段合并为并发只读集合
// 若文件内全局段解析失败则返回ok为false以便回退单线程精确报错并保留前序页面
// 入参: plan 多页计划
// 返回: *Globals 共享只读全局段, []*Segment 文件内全局段列表, bool 是否成功, error Context取消错误
func (d *Document) predecodePlanGlobals(plan *multiPagePlan) (*Globals, []*Segment, bool, error) {
	if len(plan.globalSegs) == 0 {
		if d.globalContext == nil {
			return nil, nil, true, nil
		}
		return &Globals{
			segmentList:  d.globalContext.segmentList,
			segmentIndex: d.globalContext.segmentIndex,
			hasData:      len(d.globalContext.segmentIndex) > 0,
		}, nil, true, nil
	}
	gStream := NewBitStream(d.stream.data, 0)
	gStream.SetLittleEndian(d.stream.littleEndian)
	gdoc := &Document{
		stream:        gStream,
		globalContext: d.globalContext,
		segmentIndex:  make(map[uint32]*Segment, len(plan.globalSegs)),
		randomAccess:  d.randomAccess,
		Grouped:       d.Grouped,
		ctx:           d.ctx,
	}
	if d.Grouped {
		gdoc.groupedLastRef = make(map[uint32]int)
		for idx, entry := range plan.globalSegs {
			for _, refNum := range entry.seg.ReferredToSegmentNumbers {
				gdoc.groupedLastRef[refNum] = idx
			}
		}
	}
	globalOK := false
	defer func() {
		if !globalOK {
			for _, s := range gdoc.segmentList {
				gdoc.releaseSegmentData(s)
			}
		}
	}()
	for idx := range plan.globalSegs {
		if err := checkContext(d.ctx); err != nil {
			return nil, nil, false, err
		}
		entry := &plan.globalSegs[idx]
		seg := cloneSegmentHeader(&entry.seg)
		if d.Grouped && seg.DataLength == 0 {
			gdoc.addSegment(seg)
			continue
		}
		gdoc.stream.SetOffset(entry.dataOffset)
		gdoc.offset = entry.dataOffset
		gdoc.segment = seg
		ret := gdoc.ParseSegmentData(seg)
		if ret != ResultSuccess {
			if err := checkContext(d.ctx); err != nil {
				return nil, nil, false, err
			}
			return nil, nil, false, nil
		}
		gdoc.addSegment(seg)
		if d.Grouped {
			gdoc.releaseDeferredNonRetained(seg, idx)
		} else {
			gdoc.releaseDeferredNonRetained(seg, -1)
		}
	}
	extCount := 0
	if d.globalContext != nil {
		extCount = len(d.globalContext.segmentIndex)
	}
	mergedIndex := make(map[uint32]*Segment, extCount+len(gdoc.segmentIndex))
	mergedList := make([]*Segment, 0, extCount+len(gdoc.segmentList))
	if d.globalContext != nil {
		for k, v := range d.globalContext.segmentIndex {
			mergedIndex[k] = v
		}
		mergedList = append(mergedList, d.globalContext.segmentList...)
	}
	for k, v := range gdoc.segmentIndex {
		mergedIndex[k] = v
	}
	mergedList = append(mergedList, gdoc.segmentList...)
	globalOK = true
	return &Globals{
		segmentList:  mergedList,
		segmentIndex: mergedIndex,
		hasData:      len(mergedIndex) > 0,
	}, gdoc.segmentList, true, nil
}

// decodePlanPage 在隔离文档上下文中解码单个页面的段集合并产出结果图像或打包位图
// 入参: ctx 上下文, sharedGlobals 共享只读全局段, pageSegs 本页段集合, packed 是否返回1位打包位图, regionWorkers 页内区域并发核数
// 返回: pageDecodeResult 页面解码结果
func (d *Document) decodePlanPage(ctx context.Context, sharedGlobals *Globals, pageSegs []scannedSegment, packed bool, regionWorkers int) pageDecodeResult {
	pStream := NewBitStream(d.stream.data, 0)
	pStream.SetLittleEndian(d.stream.littleEndian)
	pdoc := &Document{
		stream:        pStream,
		globalContext: sharedGlobals.attachDocument(ctx),
		segmentIndex:  make(map[uint32]*Segment, len(pageSegs)),
		randomAccess:  d.randomAccess,
		Grouped:       d.Grouped,
		retainPage:    packed,
		ctx:           ctx,
		workers:       regionWorkers,
	}
	if d.Grouped {
		pdoc.groupedLastRef = make(map[uint32]int)
		for idx, entry := range pageSegs {
			for _, refNum := range entry.seg.ReferredToSegmentNumbers {
				pdoc.groupedLastRef[refNum] = idx
			}
		}
	}
	defer func() {
		pdoc.releaseCurrentPage()
		for _, seg := range pdoc.segmentList {
			pdoc.releaseSegmentData(seg)
		}
	}()
	for idx := 0; idx < len(pageSegs); {
		if err := checkContext(ctx); err != nil {
			return pageDecodeResult{err: err}
		}
		if rw := pdoc.effectiveRegionWorkers(); rw > 1 {
			if batch, ok := pdoc.collectPlanRegionBatch(pageSegs, idx); ok {
				if bRet := pdoc.decodeImmediateRegionBatch(batch, rw, d.Grouped, true); bRet != ResultSuccess {
					if pdoc.err != nil {
						return pageDecodeResult{err: pdoc.err}
					}
					return pageDecodeResult{err: errors.New("decoding failed")}
				}
				idx += len(batch)
				continue
			}
		}
		entry := &pageSegs[idx]
		seg := cloneSegmentHeader(&entry.seg)
		if d.Grouped && seg.DataLength == 0 && seg.Flags.Type != 49 {
			pdoc.addSegment(seg)
			idx++
			continue
		}
		pdoc.stream.SetOffset(entry.dataOffset)
		pdoc.offset = entry.dataOffset
		pdoc.segment = seg
		ret := pdoc.ParseSegmentData(seg)
		if ret == ResultFailure {
			if pdoc.err != nil {
				return pageDecodeResult{err: pdoc.err}
			}
			return pageDecodeResult{err: errors.New("decoding failed")}
		}
		pdoc.addSegment(seg)
		if ret == ResultPageCompleted {
			break
		}
		if d.Grouped {
			pdoc.releaseDeferredNonRetained(seg, idx)
		} else {
			pdoc.releaseDeferredNonRetained(seg, -1)
		}
		idx++
	}
	if pdoc.page == nil {
		return pageDecodeResult{err: errors.New("page completed but no image found")}
	}
	var pi *PageInfo
	if len(pdoc.pageInfoList) > 0 {
		copied := *pdoc.pageInfoList[len(pdoc.pageInfoList)-1]
		pi = &copied
	}
	if packed {
		if pdoc.colorPage != nil {
			return pageDecodeResult{err: ErrColorPage}
		}
		bm := pdoc.page.PackedBitmap()
		pdoc.pagePooled = false
		pdoc.releaseCurrentPage()
		return pageDecodeResult{packed: bm, pageInfo: pi}
	}
	img := pdoc.pageImage()
	pdoc.releaseCurrentPage()
	return pageDecodeResult{img: img, pageInfo: pi}
}

// effectiveRegionWorkers 返回当前文档可用于单页区域段并发解码的核数
// 返回: int 并发核数
func (d *Document) effectiveRegionWorkers() int {
	if !d.inPage || d.colorPage != nil || d.page == nil || len(d.pageInfoList) == 0 || d.regionOut != nil {
		return 1
	}
	return resolveWorkers(d.workers)
}

// recordBatchDroppedRefs 将段触发延迟释放且无后续分组引用的段号记录到排除集合
// 入参: seg 当前段, groupedIdx 分组模式段索引，顺序模式为-1, dropped 排除集合
// 返回: map[uint32]bool 更新后的排除集合
func (d *Document) recordBatchDroppedRefs(seg *Segment, groupedIdx int, dropped map[uint32]bool) map[uint32]bool {
	if seg == nil || len(seg.retainBits) == 0 || d.segmentIndex == nil {
		return dropped
	}
	for i, refNum := range seg.ReferredToSegmentNumbers {
		if i >= len(seg.retainBits) || seg.retainBits[i] {
			continue
		}
		refSeg := d.segmentIndex[refNum]
		if refSeg == nil || !refSeg.Flags.DeferredNonRetain || refSeg.released {
			continue
		}
		if groupedIdx >= 0 && d.groupedLastRef != nil {
			if lastIdx, ok := d.groupedLastRef[refNum]; ok && groupedIdx < lastIdx {
				continue
			}
		}
		if dropped == nil {
			dropped = make(map[uint32]bool)
		}
		dropped[refNum] = true
	}
	return dropped
}

// collectSequentialRegionBatch 顺序模式下以只读扫描流向前探测连续可并发的定长立即区域段批次
// 入参: first 已解析段头的首个段, firstOffset 首个段数据偏移
// 返回: []regionBatchItem 批次列表, bool 是否满足并发条件
func (d *Document) collectSequentialRegionBatch(first *Segment, firstOffset uint32) ([]regionBatchItem, bool) {
	if !isParallelImmediateRegionSeg(first) {
		return nil, false
	}
	totalLen := uint32(len(d.stream.data))
	if first.DataLength > totalLen-firstOffset {
		return nil, false
	}
	px, ok := peekRegionPixels(d.stream.data, firstOffset, first.DataLength, d.stream.littleEndian)
	if !ok {
		return nil, false
	}
	nextOff := firstOffset + first.DataLength
	if nextOff >= totalLen {
		return nil, false
	}
	scanStream := NewBitStream(d.stream.data, 0)
	scanStream.SetOffset(nextOff)
	scanStream.SetLittleEndian(d.stream.littleEndian)
	scanDoc := &Document{
		stream:       scanStream,
		randomAccess: d.randomAccess,
		ctx:          d.ctx,
	}
	second := NewSegment()
	if scanDoc.ParseSegmentHeader(second) != ResultSuccess || !isParallelImmediateRegionSeg(second) ||
		second.PageAssociation != first.PageAssociation {
		return nil, false
	}
	secondOff := scanStream.GetOffset()
	if second.DataLength > totalLen-secondOff {
		return nil, false
	}
	px2, ok := peekRegionPixels(d.stream.data, secondOff, second.DataLength, d.stream.littleEndian)
	if !ok {
		return nil, false
	}
	dropped := d.recordBatchDroppedRefs(first, -1, nil)
	if refsHitDropped(second, dropped) {
		return nil, false
	}
	batchNums := map[uint32]bool{first.Number: true}
	if refsHitDropped(second, batchNums) {
		return nil, false
	}
	batchNums[second.Number] = true
	batch := make([]regionBatchItem, 0, 8)
	batch = append(batch, regionBatchItem{seg: first, dataOffset: firstOffset, groupedIdx: -1})
	batch = append(batch, regionBatchItem{seg: second, dataOffset: secondOff, groupedIdx: -1})
	totalPixels := px + px2
	dropped = d.recordBatchDroppedRefs(second, -1, dropped)
	scanStream.SetOffset(secondOff + second.DataLength)
	for len(batch) < parallelRegionMaxBatch && scanStream.GetByteLeft() > 0 {
		cand := NewSegment()
		if scanDoc.ParseSegmentHeader(cand) != ResultSuccess || !isParallelImmediateRegionSeg(cand) ||
			cand.PageAssociation != first.PageAssociation {
			break
		}
		candOff := scanStream.GetOffset()
		if cand.DataLength > totalLen-candOff || refsHitDropped(cand, dropped) || refsHitDropped(cand, batchNums) {
			break
		}
		cpx, ok := peekRegionPixels(d.stream.data, candOff, cand.DataLength, d.stream.littleEndian)
		if !ok {
			break
		}
		batchNums[cand.Number] = true
		batch = append(batch, regionBatchItem{seg: cand, dataOffset: candOff, groupedIdx: -1})
		totalPixels += cpx
		dropped = d.recordBatchDroppedRefs(cand, -1, dropped)
		scanStream.SetOffset(candOff + cand.DataLength)
	}
	if totalPixels < parallelRegionMinPixels {
		return nil, false
	}
	return batch, true
}

// collectGroupedRegionBatch 分组模式下从当前索引收集连续可并发的定长立即区域段批次
// 返回: []regionBatchItem 批次列表, bool 是否满足并发条件
func (d *Document) collectGroupedRegionBatch() ([]regionBatchItem, bool) {
	if d.groupedIndex+1 >= len(d.segmentList) {
		return nil, false
	}
	first := d.segmentList[d.groupedIndex]
	if !isParallelImmediateRegionSeg(first) {
		return nil, false
	}
	totalLen := uint32(len(d.stream.data))
	curOff := d.groupedOffset
	if first.DataLength > totalLen-curOff {
		return nil, false
	}
	px, ok := peekRegionPixels(d.stream.data, curOff, first.DataLength, d.stream.littleEndian)
	if !ok {
		return nil, false
	}
	secondIdx := d.groupedIndex + 1
	second := d.segmentList[secondIdx]
	secondOff := curOff + first.DataLength
	if !isParallelImmediateRegionSeg(second) || second.PageAssociation != first.PageAssociation ||
		second.DataLength > totalLen-secondOff {
		return nil, false
	}
	px2, ok := peekRegionPixels(d.stream.data, secondOff, second.DataLength, d.stream.littleEndian)
	if !ok {
		return nil, false
	}
	dropped := d.recordBatchDroppedRefs(first, d.groupedIndex, nil)
	if refsHitDropped(second, dropped) {
		return nil, false
	}
	batchNums := map[uint32]bool{first.Number: true}
	if refsHitDropped(second, batchNums) {
		return nil, false
	}
	batchNums[second.Number] = true
	batch := make([]regionBatchItem, 0, 8)
	batch = append(batch, regionBatchItem{seg: first, dataOffset: curOff, groupedIdx: d.groupedIndex})
	batch = append(batch, regionBatchItem{seg: second, dataOffset: secondOff, groupedIdx: secondIdx})
	totalPixels := px + px2
	dropped = d.recordBatchDroppedRefs(second, secondIdx, dropped)
	curOff = secondOff + second.DataLength
	for idx := secondIdx + 1; idx < len(d.segmentList) && len(batch) < parallelRegionMaxBatch; idx++ {
		cand := d.segmentList[idx]
		if !isParallelImmediateRegionSeg(cand) || cand.PageAssociation != first.PageAssociation ||
			cand.DataLength > totalLen-curOff ||
			refsHitDropped(cand, dropped) || refsHitDropped(cand, batchNums) {
			break
		}
		cpx, ok := peekRegionPixels(d.stream.data, curOff, cand.DataLength, d.stream.littleEndian)
		if !ok {
			break
		}
		batchNums[cand.Number] = true
		batch = append(batch, regionBatchItem{seg: cand, dataOffset: curOff, groupedIdx: idx})
		totalPixels += cpx
		dropped = d.recordBatchDroppedRefs(cand, idx, dropped)
		curOff += cand.DataLength
	}
	if totalPixels < parallelRegionMinPixels {
		return nil, false
	}
	return batch, true
}

// collectPlanRegionBatch 多页计划单页解码中从当前索引收集连续可并发的定长立即区域段批次
// 入参: pageSegs 本页扫描段列表, startIdx 起始索引
// 返回: []regionBatchItem 批次列表, bool 是否满足并发条件
func (d *Document) collectPlanRegionBatch(pageSegs []scannedSegment, startIdx int) ([]regionBatchItem, bool) {
	if startIdx+1 >= len(pageSegs) {
		return nil, false
	}
	e0 := &pageSegs[startIdx]
	if !isParallelImmediateRegionSeg(&e0.seg) {
		return nil, false
	}
	totalLen := uint32(len(d.stream.data))
	if e0.seg.DataLength > totalLen-e0.dataOffset {
		return nil, false
	}
	px, ok := peekRegionPixels(d.stream.data, e0.dataOffset, e0.seg.DataLength, d.stream.littleEndian)
	if !ok {
		return nil, false
	}
	e1 := &pageSegs[startIdx+1]
	if !isParallelImmediateRegionSeg(&e1.seg) || e1.seg.PageAssociation != e0.seg.PageAssociation ||
		e1.seg.DataLength > totalLen-e1.dataOffset {
		return nil, false
	}
	px2, ok := peekRegionPixels(d.stream.data, e1.dataOffset, e1.seg.DataLength, d.stream.littleEndian)
	if !ok {
		return nil, false
	}
	gIdx0, gIdx1 := -1, -1
	if d.Grouped {
		gIdx0, gIdx1 = startIdx, startIdx+1
	}
	dropped := d.recordBatchDroppedRefs(&e0.seg, gIdx0, nil)
	if refsHitDropped(&e1.seg, dropped) {
		return nil, false
	}
	batchNums := map[uint32]bool{e0.seg.Number: true}
	if refsHitDropped(&e1.seg, batchNums) {
		return nil, false
	}
	batchNums[e1.seg.Number] = true
	batch := make([]regionBatchItem, 0, 8)
	batch = append(batch, regionBatchItem{seg: cloneSegmentHeader(&e0.seg), dataOffset: e0.dataOffset, groupedIdx: gIdx0})
	batch = append(batch, regionBatchItem{seg: cloneSegmentHeader(&e1.seg), dataOffset: e1.dataOffset, groupedIdx: gIdx1})
	totalPixels := px + px2
	dropped = d.recordBatchDroppedRefs(&e1.seg, gIdx1, dropped)
	for idx := startIdx + 2; idx < len(pageSegs) && len(batch) < parallelRegionMaxBatch; idx++ {
		en := &pageSegs[idx]
		if !isParallelImmediateRegionSeg(&en.seg) || en.seg.PageAssociation != e0.seg.PageAssociation ||
			en.seg.DataLength > totalLen-en.dataOffset ||
			refsHitDropped(&en.seg, dropped) || refsHitDropped(&en.seg, batchNums) {
			break
		}
		cpx, ok := peekRegionPixels(d.stream.data, en.dataOffset, en.seg.DataLength, d.stream.littleEndian)
		if !ok {
			break
		}
		gIdx := -1
		if d.Grouped {
			gIdx = idx
		}
		batchNums[en.seg.Number] = true
		batch = append(batch, regionBatchItem{seg: cloneSegmentHeader(&en.seg), dataOffset: en.dataOffset, groupedIdx: gIdx})
		totalPixels += cpx
		dropped = d.recordBatchDroppedRefs(&en.seg, gIdx, dropped)
	}
	if totalPixels < parallelRegionMinPixels {
		return nil, false
	}
	return batch, true
}

// planDirectBatchViews 检查并发批次是否全部为互不重叠全宽水平条带并构造零拷贝页面条带视图
// 入参: batch 连续立即区域段批次, views 栈上视图存储数组, dirty 各条带初始是否已脏标记数组
// 返回: bool 是否启用整批零拷贝原地并发解码, bool 页面默认像素值
func (d *Document) planDirectBatchViews(batch []regionBatchItem, views *[parallelRegionMaxBatch]Image, dirty *[parallelRegionMaxBatch]bool) (bool, bool) {
	if d.colorPage != nil || d.page == nil || len(d.pageInfoList) == 0 || len(batch) > parallelRegionMaxBatch {
		return false, false
	}
	pi := d.pageInfoList[len(d.pageInfoList)-1]
	pageW := d.page.Width()
	pageH := d.page.Height()
	unknownH := pi.Height == 0xFFFFFFFF
	var starts [parallelRegionMaxBatch]int32
	var heights [parallelRegionMaxBatch]int32
	var ends [parallelRegionMaxBatch]int32
	var maxEnd int32
	for i, item := range batch {
		ri, ok := peekRegionInfo(d.stream.data, item.dataOffset, item.seg.DataLength, d.stream.littleEndian)
		if !ok || ri.X != 0 || ri.Width != pageW || ri.Y < 0 || ri.Height <= 0 || int64(ri.Y)+int64(ri.Height) > math.MaxInt32 {
			return false, false
		}
		riEnd := ri.Y + ri.Height
		if !unknownH && riEnd > pageH {
			return false, false
		}
		clean := d.pageRegionClean(ri.Y, ri.Height)
		if allowed, _ := canDirectDecodeOp(composeOpFromRegionFlags(ri.Flags), pi.DefaultPixelValue, false, clean); !allowed {
			return false, false
		}
		if i > 0 && ri.Y < maxEnd {
			for j := 0; j < i; j++ {
				if ri.Y < ends[j] && riEnd > starts[j] {
					return false, false
				}
			}
		}
		starts[i] = ri.Y
		heights[i] = ri.Height
		ends[i] = riEnd
		dirty[i] = !clean
		if riEnd > maxEnd {
			maxEnd = riEnd
		}
	}
	if unknownH && maxEnd > pageH {
		d.page.Expand(maxEnd, pi.DefaultPixelValue)
		if d.page.Height() < maxEnd {
			return false, false
		}
	}
	for i := range batch {
		d.pageStripeView(starts[i], heights[i], true, &views[i])
	}
	return true, pi.DefaultPixelValue
}

// decodeImmediateRegionWorker 在只读隔离文档视图中将单个立即区域段解码到条带直写视图或池化子位图
// 入参: ctx 上下文, item 区域任务项, baseSegList 批初只读段列表, baseSegIndex 批初只读段索引, directView 可选条带直写视图, directInitPixel 页面初始像素, directDirty 条带是否已脏
// 返回: regionDecodeResult 子位图与区域元数据结果
func (d *Document) decodeImmediateRegionWorker(ctx context.Context, item regionBatchItem, baseSegList []*Segment, baseSegIndex map[uint32]*Segment, directView *Image, directInitPixel, directDirty bool) regionDecodeResult {
	wStream := NewBitStream(d.stream.data[:item.dataOffset+item.seg.DataLength], 0)
	wStream.SetOffset(item.dataOffset)
	wStream.SetLittleEndian(d.stream.littleEndian)
	var wGlobal *Document
	if d.globalContext != nil {
		wGlobal = &Document{
			segmentList:  d.globalContext.segmentList,
			segmentIndex: d.globalContext.segmentIndex,
			ctx:          ctx,
		}
	}
	out := regionDecodeResult{
		directView:      directView,
		directInitPixel: directInitPixel,
		directDirty:     directDirty,
	}
	wdoc := &Document{
		stream:        wStream,
		globalContext: wGlobal,
		segmentList:   baseSegList,
		segmentIndex:  baseSegIndex,
		randomAccess:  d.randomAccess,
		Grouped:       d.Grouped,
		inPage:        true,
		ctx:           ctx,
		regionOut:     &out,
	}
	out.ret = wdoc.ParseSegmentData(item.seg)
	out.err = wdoc.err
	if out.ret != ResultSuccess && out.img != nil {
		releasePooledImage(out.img)
		out.img = nil
	}
	return out
}

// decodeImmediateRegionBatch 并发解码一批无依赖立即区域段至页面水平条带视图或池化子位图，并严格按原段序提交到当前页面
// 入参: batch 连续立即区域段批次, workers 并发上限, grouped 是否分组模式, addSeg 是否需要向文档追加段
// 返回: Result 执行状态
func (d *Document) decodeImmediateRegionBatch(batch []regionBatchItem, workers int, grouped bool, addSeg bool) Result {
	active := min(workers, len(batch))
	commitItem := func(item regionBatchItem) {
		nextOff := item.dataOffset + item.seg.DataLength
		d.stream.SetOffset(nextOff)
		if addSeg {
			d.addSegment(item.seg)
		}
		if grouped {
			d.groupedOffset = nextOff
			d.releaseDeferredNonRetained(item.seg, item.groupedIdx)
			d.groupedIndex = item.groupedIdx + 1
		} else {
			d.releaseDeferredNonRetained(item.seg, -1)
		}
	}
	decodeItemSequential := func(item regionBatchItem) Result {
		d.stream.SetOffset(item.dataOffset)
		d.offset = item.dataOffset
		d.segment = item.seg
		ret := d.ParseSegmentData(item.seg)
		d.segment = nil
		if ret != ResultSuccess {
			return ret
		}
		commitItem(item)
		return ResultSuccess
	}
	if active < 2 {
		for _, item := range batch {
			if ret := decodeItemSequential(item); ret != ResultSuccess {
				return ret
			}
		}
		return ResultSuccess
	}
	var directViews [parallelRegionMaxBatch]Image
	var directDirty [parallelRegionMaxBatch]bool
	batchDirect, batchInitPixel := d.planDirectBatchViews(batch, &directViews, &directDirty)
	baseSegList := d.segmentList
	if grouped && !addSeg && d.groupedIndex <= len(baseSegList) {
		baseSegList = baseSegList[:d.groupedIndex]
	}
	baseSegIndex := d.segmentIndex
	workCtx, cancel := context.WithCancel(d.ctx)
	doneCh := regionDoneChanPool.Get().(chan int)
	var resBuf [parallelRegionMaxBatch]regionDecodeResult
	var ready [parallelRegionMaxBatch]bool
	var consumed [parallelRegionMaxBatch]bool
	inFlight := 0
	workersStopped := false
	stopWorkers := func() {
		if workersStopped {
			return
		}
		workersStopped = true
		cancel()
		for inFlight > 0 {
			idx := <-doneCh
			inFlight--
			ready[idx] = true
		}
		for k := 0; k < len(batch); k++ {
			if ready[k] && !consumed[k] && resBuf[k].img != nil {
				releasePooledImage(resBuf[k].img)
				resBuf[k].img = nil
			}
		}
		regionDoneChanPool.Put(doneCh)
	}
	committed := 0
	completed := 0
	commitPending := func() {
		for committed < completed {
			commitItem(batch[committed])
			committed++
		}
	}
	defer func() {
		stopWorkers()
		commitPending()
	}()
	submitTask := func(idx int) {
		var view Image
		var dirty bool
		if batchDirect {
			view = directViews[idx]
			dirty = directDirty[idx]
		}
		globalRegionPool.submit(regionPoolTask{
			doc:             d,
			ctx:             workCtx,
			item:            batch[idx],
			baseSegList:     baseSegList,
			baseSegIndex:    baseSegIndex,
			directView:      view,
			hasDirectView:   batchDirect,
			directInitPixel: batchInitPixel,
			directDirty:     dirty,
			dst:             &resBuf[idx],
			done:            doneCh,
			idx:             idx,
		}, active)
		inFlight++
	}
	nextSubmit := 0
	for ; nextSubmit < active; nextSubmit++ {
		submitTask(nextSubmit)
	}
	for i := 0; i < len(batch); i++ {
		for !ready[i] {
			idx := <-doneCh
			inFlight--
			ready[idx] = true
		}
		consumed[i] = true
		res := resBuf[i]
		resBuf[i].img = nil
		if ctxErr := checkContext(d.ctx); ctxErr != nil {
			if res.img != nil {
				releasePooledImage(res.img)
			}
			return d.fail(ctxErr)
		}
		if res.ret != ResultSuccess {
			if res.img != nil {
				releasePooledImage(res.img)
			}
			if res.err != nil {
				return d.fail(res.err)
			}
			return ResultFailure
		}
		if res.usedDirect {
			d.recordPageDirty(res.ri.Y, res.ri.Height)
		} else {
			if err := d.expandPageForRegion(&res.ri); err != nil {
				if res.img != nil {
					releasePooledImage(res.img)
				}
				return d.fail(err)
			}
			dx, dy := res.ri.X, res.ri.Y
			if res.hasRect {
				dx += res.rect.Left
				dy += res.rect.Top
			}
			d.page.ComposeFrom(dx, dy, res.img, composeOpFromRegionFlags(res.ri.Flags))
			releasePooledImage(res.img)
			d.recordPageDirty(res.ri.Y, res.ri.Height)
		}
		completed = i + 1
		if nextSubmit < len(batch) {
			submitTask(nextSubmit)
			nextSubmit++
		}
	}
	return ResultSuccess
}
