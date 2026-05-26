package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

func quoteCommand(name string, args []string) string {
	parts := []string{strconv.Quote(name)}
	for _, arg := range args {
		parts = append(parts, strconv.Quote(arg))
	}
	return strings.Join(parts, " ")
}

func splitLogLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	raw := strings.Split(text, "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimRight(line, " \t")
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func runCommandWithLog(scope string, logf func(scope, line string), dir string, name string, args ...string) (string, error) {
	return runCommandWithLogContext(context.Background(), scope, logf, dir, name, args...)
}

func runCommandWithLogContext(ctx context.Context, scope string, logf func(scope, line string), dir string, name string, args ...string) (string, error) {
	if logf != nil {
		logf(scope, "> "+quoteCommand(name, args))
	}

	cmd := hiddenCommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		if logf != nil {
			logf(scope, "启动失败: "+err.Error())
		}
		return "", err
	}

	var (
		buf bytes.Buffer
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	drain := func(r io.Reader) {
		defer wg.Done()
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			mu.Lock()
			buf.WriteString(line)
			buf.WriteByte('\n')
			mu.Unlock()
			if logf != nil {
				logf(scope, line)
			}
		}
		if err := scanner.Err(); err != nil && logf != nil {
			logf(scope, "读取输出失败: "+err.Error())
		}
	}

	wg.Add(2)
	go drain(stdout)
	go drain(stderr)
	err = cmd.Wait()
	wg.Wait()
	if err != nil && logf != nil {
		logf(scope, "退出错误: "+err.Error())
	}
	return buf.String(), err
}

func hiddenCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}
