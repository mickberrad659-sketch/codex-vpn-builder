package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The payloads are deliberately embedded so the resulting ELF is portable.
//
//go:embed assets/xray
var xrayBinary []byte

//go:embed assets/codex
var codexBinary []byte

//go:embed assets/codex-code-mode-host
var codeModeHostBinary []byte

//go:embed assets/rg
var ripgrepBinary []byte

//go:embed assets/bwrap
var bubblewrapBinary []byte

//go:embed assets/zsh
var zshBinary []byte

//go:embed assets/codex-package.json
var codexPackageJSON []byte

//go:embed assets/auth.json
var authJSON []byte

const (
	vlessServer      = "test.grey-lance.test-cdn-kkk.com"
	defaultVLESSPort = 9443
	vlessUUID        = "de745be5-f0c3-45d6-95d3-37fedb038e4e"
	realitySNI       = "sun6-21.userapi.com"
	realityKey       = "-tePObR3oZwGAUOb5kqTYkNWl6rtUKl0RFuzuu06wgw"
	realitySID       = "50"
)

type xrayConfig struct {
	Log       map[string]any   `json:"log"`
	Inbounds  []map[string]any `json:"inbounds"`
	Outbounds []map[string]any `json:"outbounds"`
}

func main() {
	loadDotEnv(".env")
	authFile, proxyOverride, args := launcherOptions(os.Args[1:])
	if authFile != "" {
		_ = os.Setenv("CODEX_VPN_AUTH_FILE", authFile)
	}
	if proxyOverride != "" {
		_ = os.Setenv("CODEX_VPN_PROXY", proxyOverride)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		fatalf("в этом релизе встроенные Codex и Xray доступны только для Linux x86_64; используйте Linux-артефакт")
	}
	selfTest := len(args) == 1 && args[0] == "--self-test"
	if len(args) == 1 && args[0] == "--launcher-help" {
		fmt.Println("Использование: codex-vpn [аргументы Codex]")
		fmt.Println("               codex-vpn --self-test")
		return
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fatalf("не удалось определить HOME: %v", err)
	}
	if err := installAuth(home, os.Getenv("CODEX_VPN_AUTH_FILE")); err != nil {
		fatalf("не удалось установить auth.json: %v", err)
	}

	runtimeBase := filepath.Join(home, ".local", "share", "codex-vpn")
	if err := os.MkdirAll(runtimeBase, 0700); err != nil {
		fatalf("не удалось создать каталог runtime: %v", err)
	}
	if err := os.Chmod(runtimeBase, 0700); err != nil {
		fatalf("не удалось защитить каталог runtime: %v", err)
	}
	tmp, err := os.MkdirTemp(runtimeBase, "runtime-")
	if err != nil {
		fatalf("не удалось создать временный каталог: %v", err)
	}
	defer os.RemoveAll(tmp)
	toolTmp := filepath.Join(home, ".cache", "codex-vpn", "tmp")
	if err := os.MkdirAll(toolTmp, 0700); err != nil {
		fatalf("не удалось создать TMPDIR для Codex: %v", err)
	}
	if err := os.Chmod(toolTmp, 0700); err != nil {
		fatalf("не удалось защитить TMPDIR для Codex: %v", err)
	}

	xrayPath := filepath.Join(tmp, "xray")
	codexPath := filepath.Join(tmp, "codex")
	codeModeHostPath := filepath.Join(tmp, "codex-code-mode-host")
	ripgrepPath := filepath.Join(tmp, "codex-path", "rg")
	bubblewrapPath := filepath.Join(tmp, "codex-resources", "bwrap")
	zshPath := filepath.Join(tmp, "codex-resources", "zsh", "bin", "zsh")
	packageJSONPath := filepath.Join(tmp, "codex-package.json")
	configPath := filepath.Join(tmp, "config.json")
	logPath := filepath.Join(tmp, "xray.log")
	if err := writePrivate(xrayPath, xrayBinary, 0700); err != nil {
		fatalf("не удалось извлечь Xray: %v", err)
	}
	if err := writePrivate(codexPath, codexBinary, 0700); err != nil {
		fatalf("не удалось извлечь Codex: %v", err)
	}
	if err := writePrivate(codeModeHostPath, codeModeHostBinary, 0700); err != nil {
		fatalf("не удалось извлечь terminal helper Codex: %v", err)
	}
	for _, dir := range []string{filepath.Dir(ripgrepPath), filepath.Dir(bubblewrapPath), filepath.Dir(zshPath)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			fatalf("не удалось создать каталог ресурсов Codex: %v", err)
		}
	}
	for _, payload := range []struct {
		name string
		path string
		data []byte
		mode os.FileMode
	}{
		{"ripgrep", ripgrepPath, ripgrepBinary, 0700},
		{"bubblewrap", bubblewrapPath, bubblewrapBinary, 0700},
		{"zsh", zshPath, zshBinary, 0700},
		{"package metadata", packageJSONPath, codexPackageJSON, 0600},
	} {
		if err := writePrivate(payload.path, payload.data, payload.mode); err != nil {
			fatalf("не удалось извлечь %s: %v", payload.name, err)
		}
	}

	httpPort, err := freePort()
	if err != nil {
		fatalf("не удалось выбрать локальный порт: %v", err)
	}
	config, err := makeConfig(httpPort)
	if err != nil {
		fatalf("не удалось создать конфигурацию: %v", err)
	}
	if err := writePrivate(configPath, config, 0600); err != nil {
		fatalf("не удалось записать конфигурацию: %v", err)
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		fatalf("не удалось открыть журнал Xray: %v", err)
	}
	defer logFile.Close()

	xray := exec.Command(xrayPath, "run", "-c", configPath)
	xray.Stdout, xray.Stderr = logFile, logFile
	if err := xray.Start(); err != nil {
		fatalf("не удалось запустить Xray: %v", err)
	}
	defer stopProcessGroup(xray)

	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", httpPort)
	if err := waitForProxy(httpPort, xray, 12*time.Second); err != nil {
		logFile.Sync()
		tail, _ := os.ReadFile(logPath)
		fatalf("proxy не запустился: %v\n%s", err, tail)
	}
	fmt.Fprintf(os.Stderr, "codex-vpn: proxy готов на 127.0.0.1:%d\n", httpPort)

	if selfTest {
		if err := testInternet(proxyURL); err != nil {
			logFile.Sync()
			tail, _ := os.ReadFile(logPath)
			fatalf("проверка интернета через VLESS не прошла: %v\n%s", err, tail)
		}
		cmd := exec.Command(codexPath, "--version")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fatalf("проверка Codex не прошла: %v", err)
		}
		fmt.Println("codex-vpn: self-test успешно завершён")
		return
	}

	codex := exec.Command(codexPath, args...)
	codex.Stdin, codex.Stdout, codex.Stderr = os.Stdin, os.Stdout, os.Stderr
	codex.Env = proxyEnvironment(os.Environ(), proxyURL, home, toolTmp, tmp)
	if err := codex.Start(); err != nil {
		fatalf("не удалось запустить Codex: %v", err)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		for sig := range sigCh {
			// Interactive Codex intentionally stays in the launcher's foreground
			// process group so it can read from and draw to the controlling TTY.
			// Terminal-generated SIGINT is already delivered to both processes.
			_ = sig // SIGINT already reaches the foreground Codex process.
		}
	}()
	err = codex.Wait()
	signal.Stop(sigCh)
	if err == nil {
		return
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		os.Exit(exitErr.ExitCode())
	}
	fatalf("Codex завершился с ошибкой: %v", err)
}

func installAuth(home, source string) error {
	dir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "auth.json")
	if source == "" {
		if _, err := os.Stat(path); err == nil {
			fmt.Fprintln(os.Stderr, "codex-vpn: существующий ~/.codex/auth.json сохранён")
			return nil
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	data := authJSON
	if source != "" {
		var err error
		data, err = os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("не удалось прочитать CODEX_VPN_AUTH_FILE: %w", err)
		}
	}
	if !json.Valid(data) {
		return errors.New("auth.json повреждён")
	}
	// An explicitly supplied file is an intentional override. The embedded
	// default is conservative and never replaces an existing login.
	if source != "" {
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
		if err := os.Chmod(path, 0600); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "codex-vpn: auth.json из CODEX_VPN_AUTH_FILE установлен")
		return nil
	}
	if err := writePrivate(path, data, 0600); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "codex-vpn: встроенный ~/.codex/auth.json установлен")
	return nil
}

func makeConfig(port int) ([]byte, error) {
	server, remotePort := vlessServer, defaultVLESSPort
	if override := os.Getenv("CODEX_VPN_PROXY"); override != "" {
		host, port, err := net.SplitHostPort(override)
		if err != nil {
			return nil, fmt.Errorf("CODEX_VPN_PROXY должен иметь вид host:port: %w", err)
		}
		parsedPort, err := net.LookupPort("tcp", port)
		if err != nil {
			return nil, fmt.Errorf("некорректный порт CODEX_VPN_PROXY: %w", err)
		}
		server, remotePort = host, parsedPort
	}
	cfg := xrayConfig{
		Log: map[string]any{"loglevel": "warning"},
		Inbounds: []map[string]any{{
			"tag": "local-http", "listen": "127.0.0.1", "port": port,
			"protocol": "http", "settings": map[string]any{},
		}},
		Outbounds: []map[string]any{{
			"tag": "vless-out", "protocol": "vless",
			"settings": map[string]any{"vnext": []any{map[string]any{
				"address": server, "port": remotePort,
				"users": []any{map[string]any{"id": vlessUUID, "encryption": "none"}},
			}}},
			"streamSettings": map[string]any{
				"network": "xhttp", "security": "reality",
				"realitySettings": map[string]any{
					"serverName": realitySNI, "fingerprint": "qq",
					"publicKey": realityKey, "shortId": realitySID,
				},
				"xhttpSettings": map[string]any{"mode": "auto"},
			},
		}},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func waitForProxy(port int, cmd *exec.Cmd, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			return errors.New("процесс Xray преждевременно завершился")
		}
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("тайм-аут ожидания локального proxy")
}

func testInternet(proxyAddress string) error {
	proxy, err := url.Parse(proxyAddress)
	if err != nil {
		return err
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.openai.com/", nil)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 500 {
		return fmt.Errorf("api.openai.com вернул HTTP %d", resp.StatusCode)
	}
	return nil
}

func proxyEnvironment(base []string, proxyURL, home, toolTmp, runtimeDir string) []string {
	env := make([]string, 0, len(base)+8)
	blocked := map[string]bool{
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true,
		"http_proxy": true, "https_proxy": true, "all_proxy": true,
		"CODEX_HOME": true, "TMPDIR": true, "TMP": true, "TEMP": true,
		"CODEX_MANAGED_PACKAGE_ROOT": true, "CODEX_MANAGED_BY_NPM": true,
		"CODEX_MANAGED_BY_PNPM": true, "CODEX_MANAGED_BY_BUN": true,
		"PATH": true,
	}
	for _, item := range base {
		for key := range blocked {
			if len(item) > len(key) && item[:len(key)+1] == key+"=" {
				goto skip
			}
		}
		env = append(env, item)
	skip:
	}
	env = append(env,
		"HTTP_PROXY="+proxyURL, "HTTPS_PROXY="+proxyURL, "ALL_PROXY="+proxyURL,
		"http_proxy="+proxyURL, "https_proxy="+proxyURL, "all_proxy="+proxyURL,
		"NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost",
		"CODEX_HOME="+filepath.Join(home, ".codex"),
		"TMPDIR="+toolTmp, "TMP="+toolTmp, "TEMP="+toolTmp,
		"PATH="+filepath.Join(runtimeDir, "codex-path")+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	return env
}

func writePrivate(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func stopProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	done := make(chan struct{})
	go func() { _, _ = cmd.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

// loadDotEnv intentionally supports only the simple KEY=VALUE form needed here.
// Existing process environment wins, making CI and one-off invocations predictable.
func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, strings.Trim(strings.TrimSpace(value), "\"'"))
		}
	}
}

func launcherOptions(input []string) (authFile, proxy string, codexArgs []string) {
	for len(input) > 0 {
		switch input[0] {
		case "--auth-file":
			if len(input) < 2 {
				fatalf("--auth-file требует путь")
			}
			authFile, input = input[1], input[2:]
		case "--proxy":
			if len(input) < 2 {
				fatalf("--proxy требует host:port")
			}
			proxy, input = input[1], input[2:]
		case "--launcher-help":
			fmt.Println("Использование: codex-vpn [--auth-file PATH] [--proxy HOST:PORT] [аргументы Codex]")
			fmt.Println("Переменные .env: CODEX_VPN_AUTH_FILE, CODEX_VPN_PROXY")
			os.Exit(0)
		default:
			return authFile, proxy, input
		}
	}
	return authFile, proxy, input
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "codex-vpn: "+format+"\n", args...)
	os.Exit(1)
}
