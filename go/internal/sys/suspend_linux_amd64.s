#include "textflag.h"

// The kernel calls suspendHandler on a signal stack. It must not use Go's
// registers or stack checks. sigreturn restores every register.
TEXT suspendHandler<>(SB),NOSPLIT|NOFRAME,$0
	MOVL	$39, AX // getpid
	SYSCALL
	CMPL	AX, ·suspendPID(SB)
	JNE	done
	MOVL	$1, AX // write
	MOVL	·suspendFD(SB), DI
	LEAQ	suspendCount<>(SB), SI
	MOVL	$8, DX
	SYSCALL
done:
	RET

TEXT suspendRestorer<>(SB),NOSPLIT|NOFRAME,$0
	MOVL	$15, AX // rt_sigreturn
	SYSCALL
	INT	$3

DATA	suspendCount<>(SB)/8, $1
GLOBL	suspendCount<>(SB), RODATA|NOPTR, $8

DATA	·suspendHandlerPC(SB)/8, $suspendHandler<>(SB)
GLOBL	·suspendHandlerPC(SB), RODATA|NOPTR, $8

DATA	·suspendRestorerPC(SB)/8, $suspendRestorer<>(SB)
GLOBL	·suspendRestorerPC(SB), RODATA|NOPTR, $8
