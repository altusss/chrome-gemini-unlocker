//go:build windows

package main

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	ansiReset     = "\x1b[0m"
	ansiBold      = "\x1b[1m"
	ansiCyan      = "\x1b[36m"
	ansiGreen     = "\x1b[32m"
	ansiYellow    = "\x1b[33m"
	ansiRed       = "\x1b[31m"
	ansiGray      = "\x1b[90m"
	ansiClearLine = "\r\x1b[2K"

	utf8CodePage                    = 65001
	enableProcessedOutput           = 0x0001
	enableVirtualTerminalProcessing = 0x0004
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procSetConsoleOutputCP = kernel32.NewProc("SetConsoleOutputCP")
	procSetConsoleCP       = kernel32.NewProc("SetConsoleCP")
	procGetConsoleMode     = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode     = kernel32.NewProc("SetConsoleMode")

	stdinReader = bufio.NewReader(os.Stdin)
)

// InitConsole enables UTF-8 (CP 65001) and ANSI virtual terminal processing on Windows.
func InitConsole() {
	procSetConsoleOutputCP.Call(uintptr(utf8CodePage))
	procSetConsoleCP.Call(uintptr(utf8CodePage))

	enableVTMode(syscall.Stdout)
	enableVTMode(syscall.Stderr)
}

func enableVTMode(handle syscall.Handle) {
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(uintptr(handle), uintptr(unsafe.Pointer(&mode)))
	if r == 0 {
		return
	}
	mode |= enableProcessedOutput | enableVirtualTerminalProcessing
	procSetConsoleMode.Call(uintptr(handle), uintptr(mode))
}

// PrintHeader renders the application title, version, and subtitle.
func PrintHeader(version string) {
	fmt.Printf("\n%s%sCHROME GEMINI UNLOCKER%s %s%s%s\n", ansiBold, ansiCyan, ansiReset, ansiGray, version, ansiReset)
	fmt.Printf("%sУтилита разблокировки боковой панели Gemini в Chrome с чистым откатом%s\n\n", ansiGray, ansiReset)
}

// PrintSection renders an active process header in cyan uppercase.
func PrintSection(title string) {
	fmt.Printf("\n%s%s%s%s\n\n", ansiBold, ansiCyan, strings.ToUpper(title), ansiReset)
}

// PrintMenu renders the interactive menu and returns the user's trimmed choice.
func PrintMenu() string {
	fmt.Printf("  %s1%s — Применить патч %s(стандартный режим)%s\n", ansiCyan, ansiReset, ansiGray, ansiReset)
	fmt.Printf("  %s2%s — Применить патч %s(агрессивный режим с --glic-automation)%s\n", ansiCyan, ansiReset, ansiGray, ansiReset)
	fmt.Printf("  %s3%s — Снять только блокировку «Только чтение» с Local State %s(для chrome://flags)%s\n", ansiCyan, ansiReset, ansiGray, ansiReset)
	fmt.Printf("  %s4%s — Полный откат изменений\n", ansiCyan, ansiReset)
	fmt.Printf("  %s0%s — Выход\n\n", ansiGray, ansiReset)
	fmt.Printf("%sВыберите действие [1/2/3/4/0]: %s", ansiGray, ansiReset)

	line, _ := stdinReader.ReadString('\n')
	return strings.TrimSpace(line)
}

// PrintWarning prints a yellow warning line with the "!" prefix.
func PrintWarning(msg string) {
	fmt.Printf("%s! %s%s\n", ansiYellow, msg, ansiReset)
}

// PrintSubWarning prints an indented yellow warning line.
func PrintSubWarning(msg string) {
	fmt.Printf("  %s! %s%s\n", ansiYellow, msg, ansiReset)
}

// PrintSubOK prints an indented green checkmark sub-item.
func PrintSubOK(msg string) {
	fmt.Printf("  %s✓%s %s\n", ansiGreen, ansiReset, msg)
}

// PrintSubKV prints an indented green checkmark sub-item in "key — value" format.
func PrintSubKV(key, value string) {
	fmt.Printf("  %s✓%s %s %s— %s%s\n", ansiGreen, ansiReset, key, ansiGray, value, ansiReset)
}

// PrintError prints a red error line with the "✗" prefix.
func PrintError(msg string) {
	fmt.Printf("%s✗ %s%s\n", ansiRed, msg, ansiReset)
}

// PrintSuccess prints a final green summary line.
func PrintSuccess(msg string) {
	fmt.Printf("\n%s✓ %s%s\n", ansiGreen, msg, ansiReset)
}

// WaitForEnter pauses execution until the user presses Enter.
func WaitForEnter() {
	fmt.Printf("\n%sНажмите Enter для выхода...%s", ansiGray, ansiReset)
	_, _ = stdinReader.ReadString('\n')
}

// Step represents a single tracked CLI step with an animated spinner.
type Step struct {
	index   int
	total   int
	title   string
	started time.Time

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// StartStep starts displaying a spinner for the given step.
func StartStep(index, total int, title string) *Step {
	s := &Step{
		index:   index,
		total:   total,
		title:   title,
		started: time.Now(),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}

	go s.runSpinner()
	return s
}

func (s *Step) runSpinner() {
	defer close(s.doneCh)

	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	frameIdx := 0
	render := func() {
		fmt.Printf("%s%s%s%s %s%d/%d%s %s",
			ansiClearLine,
			ansiCyan, frames[frameIdx], ansiReset,
			ansiGray, s.index, s.total, ansiReset,
			s.title,
		)
	}

	render()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			frameIdx = (frameIdx + 1) % len(frames)
			render()
		}
	}
}

func (s *Step) stop() time.Duration {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		<-s.doneCh
	})
	return time.Since(s.started)
}

// Success replaces the spinner line with a green checkmark and optional duration (> 0.5 s).
func (s *Step) Success() {
	elapsed := s.stop()
	dur := formatStepDuration(elapsed)
	if dur != "" {
		fmt.Printf("%s%s✓%s %s%d/%d%s %s   %s%s%s\n",
			ansiClearLine,
			ansiGreen, ansiReset,
			ansiGray, s.index, s.total, ansiReset,
			s.title,
			ansiGray, dur, ansiReset,
		)
		return
	}

	fmt.Printf("%s%s✓%s %s%d/%d%s %s\n",
		ansiClearLine,
		ansiGreen, ansiReset,
		ansiGray, s.index, s.total, ansiReset,
		s.title,
	)
}

// Fail replaces the spinner line with a red cross and prints the error message below.
func (s *Step) Fail(err error) {
	elapsed := s.stop()
	dur := formatStepDuration(elapsed)
	if dur != "" {
		fmt.Printf("%s%s✗%s %s%d/%d%s %s   %s%s%s\n",
			ansiClearLine,
			ansiRed, ansiReset,
			ansiGray, s.index, s.total, ansiReset,
			s.title,
			ansiGray, dur, ansiReset,
		)
	} else {
		fmt.Printf("%s%s✗%s %s%d/%d%s %s\n",
			ansiClearLine,
			ansiRed, ansiReset,
			ansiGray, s.index, s.total, ansiReset,
			s.title,
		)
	}
	if err != nil {
		fmt.Printf("  %s%s%s\n", ansiRed, err.Error(), ansiReset)
	}
}

func formatStepDuration(d time.Duration) string {
	if d <= 500*time.Millisecond {
		return ""
	}
	sec := int(math.Round(d.Seconds()))
	if sec < 1 {
		sec = 1
	}
	return fmt.Sprintf("%d с", sec)
}
