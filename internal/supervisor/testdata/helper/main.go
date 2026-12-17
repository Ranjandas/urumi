package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	var (
		port         int
		pidFile      string
		childPIDFile string
		portFile     string
		failOnceFile string
		readyDelay   time.Duration
		exitAfter    time.Duration
		exitCode     int
		sleepMode    bool
		ignoreTerm   bool
		logLines     string
	)
	flag.IntVar(&port, "port", 0, "loopback HTTP port to bind")
	flag.StringVar(&pidFile, "pid-file", "", "file to write self PID into")
	flag.StringVar(&childPIDFile, "child-pid-file", "", "spawn a child process and write its PID into file")
	flag.StringVar(&portFile, "port-file", "", "append bound port to file")
	flag.StringVar(&failOnceFile, "fail-once-file", "", "exit 1 on first run before file exists")
	flag.DurationVar(&readyDelay, "ready-delay", 0, "delay before serving HTTP")
	flag.DurationVar(&exitAfter, "exit-after", 0, "optional duration before self-exit")
	flag.IntVar(&exitCode, "exit-code", 0, "exit code when exiting intentionally")
	flag.BoolVar(&sleepMode, "sleep", false, "run as idle child sleeper")
	flag.BoolVar(&ignoreTerm, "ignore-term", false, "trap and ignore SIGTERM")
	flag.StringVar(&logLines, "log-lines", "", "comma-separated lines to print on stdout at startup")
	flag.Parse()

	if pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	}
	if portFile != "" && port > 0 {
		if f, err := os.OpenFile(portFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", port)
			_ = f.Close()
		}
	}
	for _, line := range strings.Split(logLines, ",") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			fmt.Println(trimmed)
		}
	}

	if ignoreTerm {
		ch := make(chan os.Signal, 8)
		signal.Notify(ch, syscall.SIGTERM, os.Interrupt)
		go func() {
			for range ch {
				fmt.Println("ignoring stop request")
			}
		}()
	}

	if sleepMode {
		for {
			time.Sleep(time.Hour)
		}
	}

	if failOnceFile != "" {
		if _, err := os.Stat(failOnceFile); os.IsNotExist(err) {
			_ = os.WriteFile(failOnceFile, []byte("tried\n"), 0o600)
			fmt.Println("first attempt simulated early exit")
			os.Exit(1)
		}
	}

	if childPIDFile != "" {
		childCmd := exec.Command(os.Args[0], "--sleep", "--pid-file", childPIDFile)
		if ignoreTerm {
			childCmd.Args = append(childCmd.Args, "--ignore-term")
		}
		if err := childCmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "spawn child: %v\n", err)
			os.Exit(1)
		}
		go func() {
			_ = childCmd.Wait()
		}()
	}

	if exitAfter > 0 {
		go func() {
			time.Sleep(exitAfter)
			os.Exit(exitCode)
		}()
	}

	if port > 0 {
		if readyDelay > 0 {
			time.Sleep(readyDelay)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
		})
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(fmt.Sprintf("helper-port=%d\n", port)))
		})
		if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port), mux); err != nil {
			fmt.Fprintf(os.Stderr, "listen failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if exitAfter == 0 && exitCode != 0 {
		os.Exit(exitCode)
	}
	for {
		time.Sleep(time.Hour)
	}
}
