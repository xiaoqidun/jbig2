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

//go:build arm64 && !purego

#include "textflag.h"

DATA expandShufLo<>+0(SB)/8, $0x0000000000000000
DATA expandShufLo<>+8(SB)/8, $0x0101010101010101
GLOBL expandShufLo<>(SB), (RODATA|NOPTR), $16

DATA expandShufHi<>+0(SB)/8, $0x0202020202020202
DATA expandShufHi<>+8(SB)/8, $0x0303030303030303
GLOBL expandShufHi<>(SB), (RODATA|NOPTR), $16

DATA expandBitMask<>+0(SB)/8, $0x0102040810204080
DATA expandBitMask<>+8(SB)/8, $0x0102040810204080
GLOBL expandBitMask<>(SB), (RODATA|NOPTR), $16

DATA neonAllOnes<>+0(SB)/8, $0xffffffffffffffff
DATA neonAllOnes<>+8(SB)/8, $0xffffffffffffffff
GLOBL neonAllOnes<>(SB), (RODATA|NOPTR), $16

TEXT ·expandPackedToGrayNEON(SB), NOSPLIT, $0-49
	MOVD dst+0(FP), R0
	MOVD dstStride+8(FP), R1
	MOVD src+16(FP), R2
	MOVD srcStride+24(FP), R3
	MOVD fullBytes+32(FP), R4
	MOVD height+40(FP), R5
	MOVBU inverted+48(FP), R6
	AND $-4, R4
	CMP $4, R4
	BLT expand_ret
	CMP $0, R5
	BLE expand_ret
	MOVD $expandShufLo<>(SB), R7
	VLD1 (R7), [V4.B16]
	MOVD $expandShufHi<>(SB), R7
	VLD1 (R7), [V5.B16]
	MOVD $expandBitMask<>(SB), R7
	VLD1 (R7), [V6.B16]
	CBNZ R6, expand_inverted
	VMOV V6.B16, V7.B16
	B expand_row_loop
expand_inverted:
	VEOR V7.B16, V7.B16, V7.B16
expand_row_loop:
	MOVD R2, R8
	MOVD R0, R9
	MOVD R4, R10
expand_loop4:
	MOVWU.P 4(R8), R11
	VMOV R11, V0.S[0]
	VTBL V4.B16, [V0.B16], V1.B16
	VTBL V5.B16, [V0.B16], V2.B16
	VAND V6.B16, V1.B16, V1.B16
	VAND V6.B16, V2.B16, V2.B16
	VCMEQ V7.B16, V1.B16, V1.B16
	VCMEQ V7.B16, V2.B16, V2.B16
	VST1.P [V1.B16, V2.B16], 32(R9)
	SUB $4, R10
	CMP $4, R10
	BGE expand_loop4
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE expand_row_loop
expand_ret:
	RET

TEXT ·invertBytesNEON(SB), NOSPLIT, $0-16
	MOVD dst+0(FP), R0
	MOVD n+8(FP), R1
	CMP $0, R1
	BLE inv_ret
	MOVD $neonAllOnes<>(SB), R2
	VLD1 (R2), [V0.B16]
	CMP $64, R1
	BLT inv_loop16_chk
inv_loop64:
	VLD1 (R0), [V1.B16, V2.B16, V3.B16, V4.B16]
	VEOR V0.B16, V1.B16, V1.B16
	VEOR V0.B16, V2.B16, V2.B16
	VEOR V0.B16, V3.B16, V3.B16
	VEOR V0.B16, V4.B16, V4.B16
	VST1.P [V1.B16, V2.B16, V3.B16, V4.B16], 64(R0)
	SUB $64, R1
	CMP $64, R1
	BGE inv_loop64
inv_loop16_chk:
	CMP $16, R1
	BLT inv_loop8_chk
inv_loop16:
	VLD1 (R0), [V1.B16]
	VEOR V0.B16, V1.B16, V1.B16
	VST1.P [V1.B16], 16(R0)
	SUB $16, R1
	CMP $16, R1
	BGE inv_loop16
inv_loop8_chk:
	CMP $8, R1
	BLT inv_loop1_chk
inv_loop8:
	MOVD (R0), R2
	MVN R2, R2
	MOVD.P R2, 8(R0)
	SUB $8, R1
	CMP $8, R1
	BGE inv_loop8
inv_loop1_chk:
	CMP $0, R1
	BLE inv_ret
inv_loop1:
	MOVBU (R0), R2
	MVN R2, R2
	MOVB.P R2, 1(R0)
	SUBS $1, R1
	BNE inv_loop1
inv_ret:
	RET

TEXT ·composeAlignedNEON(SB), NOSPLIT, $0-56
	MOVD dst+0(FP), R0
	MOVD dstStride+8(FP), R1
	MOVD src+16(FP), R2
	MOVD srcStride+24(FP), R3
	MOVD fullBytes+32(FP), R4
	MOVD height+40(FP), R5
	MOVD op+48(FP), R6
	CMP $0, R4
	BLE comp_ret
	CMP $0, R5
	BLE comp_ret
	CMP $0, R6
	BEQ comp_or_row
	CMP $1, R6
	BEQ comp_and_row
	CMP $2, R6
	BEQ comp_xor_row
	CMP $3, R6
	BEQ comp_xnor_init
	CMP $4, R6
	BEQ comp_rep_row
	RET

comp_or_row:
	MOVD R2, R8
	MOVD R0, R9
	MOVD R4, R10
	CMP $64, R10
	BLT comp_or_16_chk
comp_or_64:
	VLD1.P 64(R8), [V1.B16, V2.B16, V3.B16, V4.B16]
	VLD1 (R9), [V5.B16, V6.B16, V7.B16, V8.B16]
	VORR V1.B16, V5.B16, V5.B16
	VORR V2.B16, V6.B16, V6.B16
	VORR V3.B16, V7.B16, V7.B16
	VORR V4.B16, V8.B16, V8.B16
	VST1.P [V5.B16, V6.B16, V7.B16, V8.B16], 64(R9)
	SUB $64, R10
	CMP $64, R10
	BGE comp_or_64
comp_or_16_chk:
	CMP $16, R10
	BLT comp_or_8_chk
comp_or_16:
	VLD1.P 16(R8), [V1.B16]
	VLD1 (R9), [V5.B16]
	VORR V1.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
	CMP $16, R10
	BGE comp_or_16
comp_or_8_chk:
	CMP $8, R10
	BLT comp_or_1_chk
comp_or_8:
	MOVD.P 8(R8), R11
	MOVD (R9), R12
	ORR R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
	CMP $8, R10
	BGE comp_or_8
comp_or_1_chk:
	CMP $0, R10
	BLE comp_or_next
comp_or_1:
	MOVBU.P 1(R8), R11
	MOVBU (R9), R12
	ORR R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE comp_or_1
comp_or_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE comp_or_row
	RET

comp_and_row:
	MOVD R2, R8
	MOVD R0, R9
	MOVD R4, R10
	CMP $64, R10
	BLT comp_and_16_chk
comp_and_64:
	VLD1.P 64(R8), [V1.B16, V2.B16, V3.B16, V4.B16]
	VLD1 (R9), [V5.B16, V6.B16, V7.B16, V8.B16]
	VAND V1.B16, V5.B16, V5.B16
	VAND V2.B16, V6.B16, V6.B16
	VAND V3.B16, V7.B16, V7.B16
	VAND V4.B16, V8.B16, V8.B16
	VST1.P [V5.B16, V6.B16, V7.B16, V8.B16], 64(R9)
	SUB $64, R10
	CMP $64, R10
	BGE comp_and_64
comp_and_16_chk:
	CMP $16, R10
	BLT comp_and_8_chk
comp_and_16:
	VLD1.P 16(R8), [V1.B16]
	VLD1 (R9), [V5.B16]
	VAND V1.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
	CMP $16, R10
	BGE comp_and_16
comp_and_8_chk:
	CMP $8, R10
	BLT comp_and_1_chk
comp_and_8:
	MOVD.P 8(R8), R11
	MOVD (R9), R12
	AND R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
	CMP $8, R10
	BGE comp_and_8
comp_and_1_chk:
	CMP $0, R10
	BLE comp_and_next
comp_and_1:
	MOVBU.P 1(R8), R11
	MOVBU (R9), R12
	AND R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE comp_and_1
comp_and_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE comp_and_row
	RET

comp_xor_row:
	MOVD R2, R8
	MOVD R0, R9
	MOVD R4, R10
	CMP $64, R10
	BLT comp_xor_16_chk
comp_xor_64:
	VLD1.P 64(R8), [V1.B16, V2.B16, V3.B16, V4.B16]
	VLD1 (R9), [V5.B16, V6.B16, V7.B16, V8.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VEOR V2.B16, V6.B16, V6.B16
	VEOR V3.B16, V7.B16, V7.B16
	VEOR V4.B16, V8.B16, V8.B16
	VST1.P [V5.B16, V6.B16, V7.B16, V8.B16], 64(R9)
	SUB $64, R10
	CMP $64, R10
	BGE comp_xor_64
comp_xor_16_chk:
	CMP $16, R10
	BLT comp_xor_8_chk
comp_xor_16:
	VLD1.P 16(R8), [V1.B16]
	VLD1 (R9), [V5.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
	CMP $16, R10
	BGE comp_xor_16
comp_xor_8_chk:
	CMP $8, R10
	BLT comp_xor_1_chk
comp_xor_8:
	MOVD.P 8(R8), R11
	MOVD (R9), R12
	EOR R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
	CMP $8, R10
	BGE comp_xor_8
comp_xor_1_chk:
	CMP $0, R10
	BLE comp_xor_next
comp_xor_1:
	MOVBU.P 1(R8), R11
	MOVBU (R9), R12
	EOR R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE comp_xor_1
comp_xor_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE comp_xor_row
	RET

comp_xnor_init:
	MOVD $neonAllOnes<>(SB), R7
	VLD1 (R7), [V0.B16]
comp_xnor_row:
	MOVD R2, R8
	MOVD R0, R9
	MOVD R4, R10
	CMP $64, R10
	BLT comp_xnor_16_chk
comp_xnor_64:
	VLD1.P 64(R8), [V1.B16, V2.B16, V3.B16, V4.B16]
	VLD1 (R9), [V5.B16, V6.B16, V7.B16, V8.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VEOR V2.B16, V6.B16, V6.B16
	VEOR V3.B16, V7.B16, V7.B16
	VEOR V4.B16, V8.B16, V8.B16
	VEOR V0.B16, V5.B16, V5.B16
	VEOR V0.B16, V6.B16, V6.B16
	VEOR V0.B16, V7.B16, V7.B16
	VEOR V0.B16, V8.B16, V8.B16
	VST1.P [V5.B16, V6.B16, V7.B16, V8.B16], 64(R9)
	SUB $64, R10
	CMP $64, R10
	BGE comp_xnor_64
comp_xnor_16_chk:
	CMP $16, R10
	BLT comp_xnor_8_chk
comp_xnor_16:
	VLD1.P 16(R8), [V1.B16]
	VLD1 (R9), [V5.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VEOR V0.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
	CMP $16, R10
	BGE comp_xnor_16
comp_xnor_8_chk:
	CMP $8, R10
	BLT comp_xnor_1_chk
comp_xnor_8:
	MOVD.P 8(R8), R11
	MOVD (R9), R12
	EON R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
	CMP $8, R10
	BGE comp_xnor_8
comp_xnor_1_chk:
	CMP $0, R10
	BLE comp_xnor_next
comp_xnor_1:
	MOVBU.P 1(R8), R11
	MOVBU (R9), R12
	EON R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE comp_xnor_1
comp_xnor_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE comp_xnor_row
	RET

comp_rep_row:
	MOVD R2, R8
	MOVD R0, R9
	MOVD R4, R10
	CMP $64, R10
	BLT comp_rep_16_chk
comp_rep_64:
	VLD1.P 64(R8), [V1.B16, V2.B16, V3.B16, V4.B16]
	VST1.P [V1.B16, V2.B16, V3.B16, V4.B16], 64(R9)
	SUB $64, R10
	CMP $64, R10
	BGE comp_rep_64
comp_rep_16_chk:
	CMP $16, R10
	BLT comp_rep_8_chk
comp_rep_16:
	VLD1.P 16(R8), [V1.B16]
	VST1.P [V1.B16], 16(R9)
	SUB $16, R10
	CMP $16, R10
	BGE comp_rep_16
comp_rep_8_chk:
	CMP $8, R10
	BLT comp_rep_1_chk
comp_rep_8:
	MOVD.P 8(R8), R11
	MOVD.P R11, 8(R9)
	SUB $8, R10
	CMP $8, R10
	BGE comp_rep_8
comp_rep_1_chk:
	CMP $0, R10
	BLE comp_rep_next
comp_rep_1:
	MOVBU.P 1(R8), R11
	MOVB.P R11, 1(R9)
	SUBS $1, R10
	BNE comp_rep_1
comp_rep_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE comp_rep_row
comp_ret:
	RET

TEXT ·composeWideNEON(SB), NOSPLIT, $0-72
	MOVD dst+0(FP), R0
	MOVD dstStride+8(FP), R1
	MOVD src+16(FP), R2
	MOVD srcStride+24(FP), R3
	MOVD midBytes+32(FP), R4
	MOVD height+40(FP), R5
	MOVD shift+48(FP), R6
	MOVD tailBits+56(FP), R11
	CMP $0, R5
	BLE wide_ret
	CMP $0, R4
	BLT wide_ret
	MOVD $8, R7
	SUB R6, R7, R7
	VDUP R7, V16.B16
	NEG R6, R12
	VDUP R12, V17.B16
	MOVD $0xFF, R14
	LSR R6, R14, R14
	MOVD $0, R15
	MOVD $0, R16
	CMP $0, R11
	BLE wide_dispatch
	MOVD $8, R12
	SUB R11, R12, R12
	MOVD $0xFF, R15
	LSL R12, R15, R15
	AND $0xFF, R15, R15
	CMP R6, R11
	BLE wide_dispatch
	MOVD $1, R16
wide_dispatch:
	MOVD op+64(FP), R12
	CMP $0, R12
	BEQ wide_or_row
	CMP $1, R12
	BEQ wide_and_init
	CMP $2, R12
	BEQ wide_xor_row
	CMP $3, R12
	BEQ wide_xnor_init
	CMP $4, R12
	BEQ wide_rep_init
	RET

wide_or_row:
	MOVBU (R2), R11
	LSR R6, R11, R11
	MOVBU (R0), R12
	ORR R11, R12, R12
	MOVB R12, (R0)
	ADD $1, R2, R8
	ADD $1, R0, R9
	MOVD R4, R10
	CMP $32, R10
	BLT wide_or_16_chk
wide_or_32:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16, V2.B16]
	VLD1.P 32(R8), [V3.B16, V4.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V16.B16, V2.B16, V2.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VUSHL V17.B16, V4.B16, V4.B16
	VORR V3.B16, V1.B16, V1.B16
	VORR V4.B16, V2.B16, V2.B16
	VLD1 (R9), [V5.B16, V6.B16]
	VORR V1.B16, V5.B16, V5.B16
	VORR V2.B16, V6.B16, V6.B16
	VST1.P [V5.B16, V6.B16], 32(R9)
	SUB $32, R10
	CMP $32, R10
	BGE wide_or_32
wide_or_16_chk:
	CMP $16, R10
	BLT wide_or_8_chk
wide_or_16:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16]
	VLD1.P 16(R8), [V3.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VORR V3.B16, V1.B16, V1.B16
	VLD1 (R9), [V5.B16]
	VORR V1.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
wide_or_8_chk:
	CMP $8, R10
	BLT wide_or_1_chk
wide_or_8:
	MOVD -1(R8), R11
	MOVD.P 8(R8), R12
	VMOV R11, V1.D[0]
	VMOV R12, V3.D[0]
	VUSHL V16.B8, V1.B8, V1.B8
	VUSHL V17.B8, V3.B8, V3.B8
	VORR V3.B8, V1.B8, V1.B8
	VMOV V1.D[0], R11
	MOVD (R9), R12
	ORR R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
wide_or_1_chk:
	CMP $0, R10
	BLE wide_or_tail
wide_or_1:
	MOVBU -1(R8), R11
	MOVBU.P 1(R8), R12
	LSL R7, R11, R11
	LSR R6, R12, R12
	ORR R12, R11, R11
	MOVBU (R9), R12
	ORR R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE wide_or_1
wide_or_tail:
	CBZ R15, wide_or_next
	MOVBU -1(R8), R11
	LSL R7, R11, R11
	CBZ R16, wide_or_tail_apply
	MOVBU (R8), R12
	LSR R6, R12, R12
	ORR R12, R11, R11
wide_or_tail_apply:
	AND R15, R11, R11
	MOVBU (R9), R12
	ORR R11, R12, R12
	MOVB R12, (R9)
wide_or_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE wide_or_row
	RET

wide_and_init:
	EOR $0xFF, R14, R14
wide_and_row:
	MOVBU (R2), R11
	LSR R6, R11, R11
	ORR R14, R11, R11
	MOVBU (R0), R12
	AND R11, R12, R12
	MOVB R12, (R0)
	ADD $1, R2, R8
	ADD $1, R0, R9
	MOVD R4, R10
	CMP $32, R10
	BLT wide_and_16_chk
wide_and_32:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16, V2.B16]
	VLD1.P 32(R8), [V3.B16, V4.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V16.B16, V2.B16, V2.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VUSHL V17.B16, V4.B16, V4.B16
	VORR V3.B16, V1.B16, V1.B16
	VORR V4.B16, V2.B16, V2.B16
	VLD1 (R9), [V5.B16, V6.B16]
	VAND V1.B16, V5.B16, V5.B16
	VAND V2.B16, V6.B16, V6.B16
	VST1.P [V5.B16, V6.B16], 32(R9)
	SUB $32, R10
	CMP $32, R10
	BGE wide_and_32
wide_and_16_chk:
	CMP $16, R10
	BLT wide_and_8_chk
wide_and_16:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16]
	VLD1.P 16(R8), [V3.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VORR V3.B16, V1.B16, V1.B16
	VLD1 (R9), [V5.B16]
	VAND V1.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
wide_and_8_chk:
	CMP $8, R10
	BLT wide_and_1_chk
wide_and_8:
	MOVD -1(R8), R11
	MOVD.P 8(R8), R12
	VMOV R11, V1.D[0]
	VMOV R12, V3.D[0]
	VUSHL V16.B8, V1.B8, V1.B8
	VUSHL V17.B8, V3.B8, V3.B8
	VORR V3.B8, V1.B8, V1.B8
	VMOV V1.D[0], R11
	MOVD (R9), R12
	AND R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
wide_and_1_chk:
	CMP $0, R10
	BLE wide_and_tail
wide_and_1:
	MOVBU -1(R8), R11
	MOVBU.P 1(R8), R12
	LSL R7, R11, R11
	LSR R6, R12, R12
	ORR R12, R11, R11
	MOVBU (R9), R12
	AND R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE wide_and_1
wide_and_tail:
	CBZ R15, wide_and_next
	MOVBU -1(R8), R11
	LSL R7, R11, R11
	CBZ R16, wide_and_tail_apply
	MOVBU (R8), R12
	LSR R6, R12, R12
	ORR R12, R11, R11
wide_and_tail_apply:
	AND R15, R11, R11
	EOR $0xFF, R15, R13
	ORR R13, R11, R11
	MOVBU (R9), R12
	AND R11, R12, R12
	MOVB R12, (R9)
wide_and_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE wide_and_row
	RET

wide_xor_row:
	MOVBU (R2), R11
	LSR R6, R11, R11
	MOVBU (R0), R12
	EOR R11, R12, R12
	MOVB R12, (R0)
	ADD $1, R2, R8
	ADD $1, R0, R9
	MOVD R4, R10
	CMP $32, R10
	BLT wide_xor_16_chk
wide_xor_32:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16, V2.B16]
	VLD1.P 32(R8), [V3.B16, V4.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V16.B16, V2.B16, V2.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VUSHL V17.B16, V4.B16, V4.B16
	VORR V3.B16, V1.B16, V1.B16
	VORR V4.B16, V2.B16, V2.B16
	VLD1 (R9), [V5.B16, V6.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VEOR V2.B16, V6.B16, V6.B16
	VST1.P [V5.B16, V6.B16], 32(R9)
	SUB $32, R10
	CMP $32, R10
	BGE wide_xor_32
wide_xor_16_chk:
	CMP $16, R10
	BLT wide_xor_8_chk
wide_xor_16:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16]
	VLD1.P 16(R8), [V3.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VORR V3.B16, V1.B16, V1.B16
	VLD1 (R9), [V5.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
wide_xor_8_chk:
	CMP $8, R10
	BLT wide_xor_1_chk
wide_xor_8:
	MOVD -1(R8), R11
	MOVD.P 8(R8), R12
	VMOV R11, V1.D[0]
	VMOV R12, V3.D[0]
	VUSHL V16.B8, V1.B8, V1.B8
	VUSHL V17.B8, V3.B8, V3.B8
	VORR V3.B8, V1.B8, V1.B8
	VMOV V1.D[0], R11
	MOVD (R9), R12
	EOR R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
wide_xor_1_chk:
	CMP $0, R10
	BLE wide_xor_tail
wide_xor_1:
	MOVBU -1(R8), R11
	MOVBU.P 1(R8), R12
	LSL R7, R11, R11
	LSR R6, R12, R12
	ORR R12, R11, R11
	MOVBU (R9), R12
	EOR R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE wide_xor_1
wide_xor_tail:
	CBZ R15, wide_xor_next
	MOVBU -1(R8), R11
	LSL R7, R11, R11
	CBZ R16, wide_xor_tail_apply
	MOVBU (R8), R12
	LSR R6, R12, R12
	ORR R12, R11, R11
wide_xor_tail_apply:
	AND R15, R11, R11
	MOVBU (R9), R12
	EOR R11, R12, R12
	MOVB R12, (R9)
wide_xor_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE wide_xor_row
	RET

wide_xnor_init:
	MOVD $neonAllOnes<>(SB), R12
	VLD1 (R12), [V0.B16]
wide_xnor_row:
	MOVBU (R2), R11
	LSR R6, R11, R11
	BIC R11, R14, R11
	MOVBU (R0), R12
	EOR R11, R12, R12
	MOVB R12, (R0)
	ADD $1, R2, R8
	ADD $1, R0, R9
	MOVD R4, R10
	CMP $32, R10
	BLT wide_xnor_16_chk
wide_xnor_32:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16, V2.B16]
	VLD1.P 32(R8), [V3.B16, V4.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V16.B16, V2.B16, V2.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VUSHL V17.B16, V4.B16, V4.B16
	VORR V3.B16, V1.B16, V1.B16
	VORR V4.B16, V2.B16, V2.B16
	VLD1 (R9), [V5.B16, V6.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VEOR V2.B16, V6.B16, V6.B16
	VEOR V0.B16, V5.B16, V5.B16
	VEOR V0.B16, V6.B16, V6.B16
	VST1.P [V5.B16, V6.B16], 32(R9)
	SUB $32, R10
	CMP $32, R10
	BGE wide_xnor_32
wide_xnor_16_chk:
	CMP $16, R10
	BLT wide_xnor_8_chk
wide_xnor_16:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16]
	VLD1.P 16(R8), [V3.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VORR V3.B16, V1.B16, V1.B16
	VLD1 (R9), [V5.B16]
	VEOR V1.B16, V5.B16, V5.B16
	VEOR V0.B16, V5.B16, V5.B16
	VST1.P [V5.B16], 16(R9)
	SUB $16, R10
wide_xnor_8_chk:
	CMP $8, R10
	BLT wide_xnor_1_chk
wide_xnor_8:
	MOVD -1(R8), R11
	MOVD.P 8(R8), R12
	VMOV R11, V1.D[0]
	VMOV R12, V3.D[0]
	VUSHL V16.B8, V1.B8, V1.B8
	VUSHL V17.B8, V3.B8, V3.B8
	VORR V3.B8, V1.B8, V1.B8
	VMOV V1.D[0], R11
	MOVD (R9), R12
	EON R11, R12, R12
	MOVD.P R12, 8(R9)
	SUB $8, R10
wide_xnor_1_chk:
	CMP $0, R10
	BLE wide_xnor_tail
wide_xnor_1:
	MOVBU -1(R8), R11
	MOVBU.P 1(R8), R12
	LSL R7, R11, R11
	LSR R6, R12, R12
	ORR R12, R11, R11
	MOVBU (R9), R12
	EON R11, R12, R12
	MOVB.P R12, 1(R9)
	SUBS $1, R10
	BNE wide_xnor_1
wide_xnor_tail:
	CBZ R15, wide_xnor_next
	MOVBU -1(R8), R11
	LSL R7, R11, R11
	CBZ R16, wide_xnor_tail_apply
	MOVBU (R8), R12
	LSR R6, R12, R12
	ORR R12, R11, R11
wide_xnor_tail_apply:
	BIC R11, R15, R11
	MOVBU (R9), R12
	EOR R11, R12, R12
	MOVB R12, (R9)
wide_xnor_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE wide_xnor_row
	RET

wide_rep_init:
	EOR $0xFF, R14, R14
wide_rep_row:
	MOVBU (R2), R11
	LSR R6, R11, R11
	MOVBU (R0), R12
	AND R14, R12, R12
	ORR R11, R12, R12
	MOVB R12, (R0)
	ADD $1, R2, R8
	ADD $1, R0, R9
	MOVD R4, R10
	CMP $32, R10
	BLT wide_rep_16_chk
wide_rep_32:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16, V2.B16]
	VLD1.P 32(R8), [V3.B16, V4.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V16.B16, V2.B16, V2.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VUSHL V17.B16, V4.B16, V4.B16
	VORR V3.B16, V1.B16, V1.B16
	VORR V4.B16, V2.B16, V2.B16
	VST1.P [V1.B16, V2.B16], 32(R9)
	SUB $32, R10
	CMP $32, R10
	BGE wide_rep_32
wide_rep_16_chk:
	CMP $16, R10
	BLT wide_rep_8_chk
wide_rep_16:
	SUB $1, R8, R13
	VLD1 (R13), [V1.B16]
	VLD1.P 16(R8), [V3.B16]
	VUSHL V16.B16, V1.B16, V1.B16
	VUSHL V17.B16, V3.B16, V3.B16
	VORR V3.B16, V1.B16, V1.B16
	VST1.P [V1.B16], 16(R9)
	SUB $16, R10
wide_rep_8_chk:
	CMP $8, R10
	BLT wide_rep_1_chk
wide_rep_8:
	MOVD -1(R8), R11
	MOVD.P 8(R8), R12
	VMOV R11, V1.D[0]
	VMOV R12, V3.D[0]
	VUSHL V16.B8, V1.B8, V1.B8
	VUSHL V17.B8, V3.B8, V3.B8
	VORR V3.B8, V1.B8, V1.B8
	VMOV V1.D[0], R11
	MOVD.P R11, 8(R9)
	SUB $8, R10
wide_rep_1_chk:
	CMP $0, R10
	BLE wide_rep_tail
wide_rep_1:
	MOVBU -1(R8), R11
	MOVBU.P 1(R8), R12
	LSL R7, R11, R11
	LSR R6, R12, R12
	ORR R12, R11, R11
	MOVB.P R11, 1(R9)
	SUBS $1, R10
	BNE wide_rep_1
wide_rep_tail:
	CBZ R15, wide_rep_next
	MOVBU -1(R8), R11
	LSL R7, R11, R11
	CBZ R16, wide_rep_tail_apply
	MOVBU (R8), R12
	LSR R6, R12, R12
	ORR R12, R11, R11
wide_rep_tail_apply:
	AND R15, R11, R11
	MOVBU (R9), R12
	BIC R15, R12, R12
	ORR R11, R12, R12
	MOVB R12, (R9)
wide_rep_next:
	ADD R3, R2
	ADD R1, R0
	SUBS $1, R5
	BNE wide_rep_row
wide_ret:
	RET

TEXT ·binarizeGrayRowNEON(SB), NOSPLIT, $0-25
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD fullBytes+16(FP), R2
	MOVBU threshold+24(FP), R3
	AND $-2, R2
	CMP $2, R2
	BLT bin_gray_ret
	VDUP R3, V4.B16
	MOVD $expandBitMask<>(SB), R4
	VLD1 (R4), [V5.B16]
bin_gray_loop:
	VLD1.P 16(R1), [V0.B16]
	VCMHI V0.B16, V4.B16, V0.B16
	VAND V5.B16, V0.B16, V0.B16
	VADDP V0.B16, V0.B16, V0.B16
	VADDP V0.B16, V0.B16, V0.B16
	VADDP V0.B16, V0.B16, V0.B16
	VMOV V0.H[0], R5
	MOVH.P R5, 2(R0)
	SUBS $2, R2
	BNE bin_gray_loop
bin_gray_ret:
	RET

TEXT ·binarizeRGBARowNEON(SB), NOSPLIT, $0-40
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD fullBytes+16(FP), R2
	MOVWU threshS+24(FP), R3
	MOVD $0, R8
	CMP $0, R2
	BLE bin_rgba_ret
	MOVD $0xFF, R4
	VDUP R4, V8.B8
	VEOR V9.B16, V9.B16, V9.B16
	MOVD $19595, R4
	VDUP R4, V10.H8
	MOVD $38470, R4
	VDUP R4, V11.H8
	MOVD $7471, R4
	VDUP R4, V12.H8
	VDUP R3, V13.S4
	MOVD $expandBitMask<>(SB), R4
	VLD1 (R4), [V14.B16]
bin_rgba_loop:
	VLD1.P 32(R1), [V0.B16, V1.B16]
	VUZP1 V1.B16, V0.B16, V2.B16
	VUZP2 V1.B16, V0.B16, V3.B16
	VUZP1 V2.B16, V2.B16, V0.B16
	VUZP2 V2.B16, V2.B16, V2.B16
	VUZP1 V3.B16, V3.B16, V1.B16
	VUZP2 V3.B16, V3.B16, V3.B16
	VCMEQ V8.B8, V3.B8, V4.B8
	VCMEQ V9.B8, V3.B8, V5.B8
	VORR V4.B8, V5.B8, V5.B8
	VMOV V5.D[0], R6
	CMP $-1, R6
	BNE bin_rgba_ret
	VUSHLL $0, V0.B8, V0.H8
	VUSHLL $0, V1.B8, V1.H8
	VUSHLL $0, V2.B8, V2.H8
	VUMULL V0.H4, V10.H4, V6.S4
	VUMLAL V1.H4, V11.H4, V6.S4
	VUMLAL V2.H4, V12.H4, V6.S4
	VUMULL2 V0.H8, V10.H8, V7.S4
	VUMLAL2 V1.H8, V11.H8, V7.S4
	VUMLAL2 V2.H8, V12.H8, V7.S4
	VCMHI V6.S4, V13.S4, V6.S4
	VCMHI V7.S4, V13.S4, V7.S4
	VXTN V6.S4, V6.H4
	VXTN2 V7.S4, V6.H8
	VXTN V6.H8, V6.B8
	VAND V4.B8, V6.B8, V6.B8
	VAND V14.B8, V6.B8, V6.B8
	VADDP V6.B8, V6.B8, V6.B8
	VADDP V6.B8, V6.B8, V6.B8
	VADDP V6.B8, V6.B8, V6.B8
	VMOV V6.B[0], R6
	MOVB.P R6, 1(R0)
	ADD $1, R8
	SUBS $1, R2
	BNE bin_rgba_loop
bin_rgba_ret:
	MOVD R8, ret+32(FP)
	RET

TEXT ·packRGBARowNEON(SB), NOSPLIT, $0-32
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD fullBytes+16(FP), R2
	MOVD $0, R8
	CMP $0, R2
	BLE pack_rgba_ret
	MOVW $0xFF000000, R4
	VDUP R4, V8.S4
	MOVD $neonAllOnes<>(SB), R4
	VLD1 (R4), [V9.B16]
	MOVD $expandBitMask<>(SB), R4
	VLD1 (R4), [V14.B16]
pack_rgba_loop:
	VLD1.P 32(R1), [V0.B16, V1.B16]
	VCMEQ V8.S4, V0.S4, V2.S4
	VCMEQ V9.S4, V0.S4, V3.S4
	VCMEQ V8.S4, V1.S4, V4.S4
	VCMEQ V9.S4, V1.S4, V5.S4
	VORR V2.B16, V3.B16, V3.B16
	VORR V4.B16, V5.B16, V5.B16
	VAND V3.B16, V5.B16, V5.B16
	VMOV V5.D[0], R6
	VMOV V5.D[1], R7
	AND R6, R7, R6
	CMP $-1, R6
	BNE pack_rgba_ret
	VXTN V2.S4, V2.H4
	VXTN2 V4.S4, V2.H8
	VXTN V2.H8, V2.B8
	VAND V14.B8, V2.B8, V2.B8
	VADDP V2.B8, V2.B8, V2.B8
	VADDP V2.B8, V2.B8, V2.B8
	VADDP V2.B8, V2.B8, V2.B8
	VMOV V2.B[0], R6
	MOVB.P R6, 1(R0)
	ADD $1, R8
	SUBS $1, R2
	BNE pack_rgba_loop
pack_rgba_ret:
	MOVD R8, ret+24(FP)
	RET

TEXT ·packGrayRowNEON(SB), NOSPLIT, $0-32
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD fullBytes+16(FP), R2
	MOVD $0, R8
	AND $-2, R2
	CMP $2, R2
	BLT pack_gray_ret
	VEOR V8.B16, V8.B16, V8.B16
	MOVD $neonAllOnes<>(SB), R4
	VLD1 (R4), [V9.B16]
	MOVD $expandBitMask<>(SB), R4
	VLD1 (R4), [V14.B16]
pack_gray_loop:
	VLD1.P 16(R1), [V0.B16]
	VCMEQ V8.B16, V0.B16, V1.B16
	VCMEQ V9.B16, V0.B16, V2.B16
	VORR V1.B16, V2.B16, V2.B16
	VMOV V2.D[0], R6
	VMOV V2.D[1], R7
	AND R6, R7, R6
	CMP $-1, R6
	BNE pack_gray_ret
	VAND V14.B16, V1.B16, V1.B16
	VADDP V1.B16, V1.B16, V1.B16
	VADDP V1.B16, V1.B16, V1.B16
	VADDP V1.B16, V1.B16, V1.B16
	VMOV V1.H[0], R6
	MOVH.P R6, 2(R0)
	ADD $2, R8
	SUBS $2, R2
	BNE pack_gray_loop
pack_gray_ret:
	MOVD R8, ret+24(FP)
	RET
