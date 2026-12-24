#include "textflag.h"

// The kernel calls suspendHandler on a signal stack, with its own sigreturn as
// the return address. sigreturn restores every register.
TEXT suspendHandler<>(SB),NOSPLIT|NOFRAME,$0
	MOVD	$172, R8 // getpid
	SVC
	MOVW	·suspendPID(SB), R1
	CMPW	R0, R1
	BNE	done
	MOVW	·suspendFD(SB), R0
	MOVD	$suspendCount<>(SB), R1
	MOVD	$8, R2
	MOVD	$64, R8 // write
	SVC
done:
	RET

DATA	suspendCount<>(SB)/8, $1
GLOBL	suspendCount<>(SB), RODATA|NOPTR, $8

DATA	·suspendHandlerPC(SB)/8, $suspendHandler<>(SB)
GLOBL	·suspendHandlerPC(SB), RODATA|NOPTR, $8

DATA	·suspendRestorerPC(SB)/8, $0
GLOBL	·suspendRestorerPC(SB), RODATA|NOPTR, $8
