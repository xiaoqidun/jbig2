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
