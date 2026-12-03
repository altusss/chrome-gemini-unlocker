//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	backupSuffix = ".gemini.bak"
	shortcutName = "Chrome (Gemini).lnk"

	softCloseTimeout  = 3 * time.Second
	forceCloseTimeout = 10 * time.Second
	pollInterval      = 200 * time.Millisecond
)

// ErrBackupNotFound is returned when no backup file exists to restore.
var ErrBackupNotFound = errors.New("файл бэкапа Local State.gemini.bak не найден — откатывать нечего")

// PatchResult describes the values written during patching.
type PatchResult struct {
	VariationsCountry   string
	ConsistencyVersion  string
	ConsistencyCountry  string
	AppLocale           string
	GlicProfilesPatched int
	GlicFlagsPatched    int
}

// ChromeLaunchFlags returns the command-line flags used to bypass Glic checks.
func ChromeLaunchFlags(nuclear bool) []string {
	flags := []string{
		"--variations-override-country=us",
		"--disable-features=GlicCountryFiltering,GlicLocaleFiltering",
		"--disable-quic",
	}
	if nuclear {
		flags = append(flags, "--glic-automation")
	}
	return flags
}

// LocalStatePath returns the default path to Google Chrome's Local State file.
func LocalStatePath() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return "", errors.New("переменная окружения LOCALAPPDATA не задана")
	}
	return filepath.Join(localAppData, "Google", "Chrome", "User Data", "Local State"), nil
}

// BackupPath returns the backup file path next to Local State.
func BackupPath(localStatePath string) string {
	return localStatePath + backupSuffix
}

// setReadOnly sets or clears the Windows FILE_ATTRIBUTE_READONLY flag via Win32 API.
func setReadOnly(path string, enable bool) error {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("некорректный путь %s: %w", path, err)
	}

	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return fmt.Errorf("не удалось получить атрибуты файла %s: %w", path, err)
	}

	if enable {
		attrs |= syscall.FILE_ATTRIBUTE_READONLY
	} else {
		attrs &^= syscall.FILE_ATTRIBUTE_READONLY
	}

	if err := syscall.SetFileAttributes(ptr, attrs); err != nil {
		return fmt.Errorf("не удалось изменить атрибут Read-Only для %s: %w", path, err)
	}
	return nil
}

// isReadOnly checks whether a file has the Windows FILE_ATTRIBUTE_READONLY flag set.
func isReadOnly(path string) (bool, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return false, err
	}
	return (attrs & syscall.FILE_ATTRIBUTE_READONLY) != 0, nil
}

// CountChromeProcesses returns the number of running chrome.exe processes.
func CountChromeProcesses() (int, error) {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, fmt.Errorf("не удалось получить список процессов: %w", err)
	}
	defer syscall.CloseHandle(snapshot)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	if err := syscall.Process32First(snapshot, &entry); err != nil {
		return 0, fmt.Errorf("не удалось прочитать таблицу процессов: %w", err)
	}

	count := 0
	for {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, "chrome.exe") {
			count++
		}
		if err := syscall.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return count, nil
}

// CloseChromeProcesses gracefully closes Chrome, falling back to force termination,
// and waits until all chrome.exe processes exit so Local State is not overwritten.
func CloseChromeProcesses() (bool, error) {
	count, err := CountChromeProcesses()
	if err != nil {
		return false, err
	}
	if count == 0 {
		return false, nil
	}

	// Attempt graceful shutdown first (sends WM_CLOSE to Chrome windows).
	_ = runHidden("taskkill", "/IM", "chrome.exe")
	if waitChromeExit(softCloseTimeout) {
		time.Sleep(350 * time.Millisecond)
		return true, nil
	}

	// Force terminate remaining Chrome processes.
	_ = runHidden("taskkill", "/F", "/IM", "chrome.exe", "/T")
	if waitChromeExit(forceCloseTimeout) {
		time.Sleep(350 * time.Millisecond)
		return true, nil
	}

	return true, errors.New("не удалось завершить все процессы chrome.exe; закройте Chrome вручную и повторите попытку")
}

func waitChromeExit(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		n, err := CountChromeProcesses()
		if err == nil && n == 0 {
			return true
		}
		time.Sleep(pollInterval)
	}
	n, err := CountChromeProcesses()
	return err == nil && n == 0
}

func runHidden(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

// EnsureBackup creates Local State.gemini.bak if it does not already exist.
// Existing backups are preserved untouched so the original state is never lost.
func EnsureBackup(localStatePath string) (backupPath string, created bool, err error) {
	if _, err := os.Stat(localStatePath); err != nil {
		if os.IsNotExist(err) {
			return "", false, fmt.Errorf("файл Local State не найден: %s (убедитесь, что Chrome установлен и запускался)", localStatePath)
		}
		return "", false, fmt.Errorf("нет доступа к Local State: %w", err)
	}

	// Ensure Local State is writable before any subsequent operations.
	if err := setReadOnly(localStatePath, false); err != nil {
		return "", false, err
	}

	backupPath = BackupPath(localStatePath)
	if _, err := os.Stat(backupPath); err == nil {
		return backupPath, false, nil
	} else if !os.IsNotExist(err) {
		return "", false, fmt.Errorf("не удалось проверить бэкап: %w", err)
	}

	data, err := os.ReadFile(localStatePath)
	if err != nil {
		return "", false, fmt.Errorf("не удалось прочитать Local State для бэкапа: %w", err)
	}
	if err := writeFileAtomic(backupPath, data); err != nil {
		return "", false, fmt.Errorf("не удалось сохранить бэкап: %w", err)
	}

	return backupPath, true, nil
}

// PatchLocalState removes Read-Only, safely updates region, locale, and Glic eligibility
// keys in Chrome's Local State JSON, writes atomically, and locks the file Read-Only.
func PatchLocalState(localStatePath string) (PatchResult, error) {
	if err := setReadOnly(localStatePath, false); err != nil {
		return PatchResult{}, err
	}

	data, err := os.ReadFile(localStatePath)
	if err != nil {
		return PatchResult{}, fmt.Errorf("не удалось прочитать Local State: %w", err)
	}

	patched, res, err := patchLocalStateBytes(data)
	if err != nil {
		return PatchResult{}, err
	}

	if err := writeFileAtomic(localStatePath, patched); err != nil {
		return PatchResult{}, fmt.Errorf("не удалось записать Local State: %w", err)
	}

	if err := setReadOnly(localStatePath, true); err != nil {
		return PatchResult{}, err
	}

	return res, nil
}

func patchLocalStateBytes(data []byte) ([]byte, PatchResult, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, PatchResult{}, fmt.Errorf("ошибка разбора JSON в Local State: %w", err)
	}
	if root == nil {
		root = make(map[string]any)
	}

	// 1. variations_country -> "us"
	root["variations_country"] = "us"

	// 2. variations_permanent_consistency_country -> [existingVersion, "us"]
	var versionStr string
	if raw, ok := root["variations_permanent_consistency_country"]; ok {
		if arr, ok := raw.([]any); ok && len(arr) >= 2 {
			updated := make([]any, len(arr))
			copy(updated, arr)
			updated[1] = "us"
			root["variations_permanent_consistency_country"] = updated
			if v, ok := updated[0].(string); ok {
				versionStr = v
			}
		} else if ok && len(arr) == 1 {
			root["variations_permanent_consistency_country"] = []any{arr[0], "us"}
			if v, ok := arr[0].(string); ok {
				versionStr = v
			}
		} else {
			root["variations_permanent_consistency_country"] = []any{"", "us"}
		}
	} else {
		root["variations_permanent_consistency_country"] = []any{"", "us"}
	}

	// 3. intl.app_locale -> "en-US"
	if intlMap, ok := root["intl"].(map[string]any); ok && intlMap != nil {
		intlMap["app_locale"] = "en-US"
	} else {
		root["intl"] = map[string]any{
			"app_locale": "en-US",
		}
	}

	// 4. Recursively force every existing "is_glic_eligible" key to true
	flagsPatched := patchGlicEligibleRecursive(root)

	// 5. Ensure every profile in profile.info_cache has "is_glic_eligible": true
	profilesPatched := 0
	if profileObj, ok := root["profile"].(map[string]any); ok && profileObj != nil {
		if infoCache, ok := profileObj["info_cache"].(map[string]any); ok && infoCache != nil {
			for _, entry := range infoCache {
				profMap, ok := entry.(map[string]any)
				if !ok || profMap == nil {
					continue
				}
				profilesPatched++
				if _, exists := profMap["is_glic_eligible"]; !exists {
					profMap["is_glic_eligible"] = true
					flagsPatched++
				}
			}
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return nil, PatchResult{}, fmt.Errorf("ошибка сериализации JSON: %w", err)
	}

	out := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return out, PatchResult{
		VariationsCountry:   "us",
		ConsistencyVersion:  versionStr,
		ConsistencyCountry:  "us",
		AppLocale:           "en-US",
		GlicProfilesPatched: profilesPatched,
		GlicFlagsPatched:    flagsPatched,
	}, nil
}

func patchGlicEligibleRecursive(node any) int {
	count := 0
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			if k == "is_glic_eligible" {
				v[k] = true
				count++
			} else {
				count += patchGlicEligibleRecursive(val)
			}
		}
	case []any:
		for _, item := range v {
			count += patchGlicEligibleRecursive(item)
		}
	}
	return count
}

// UnlockLocalState removes FILE_ATTRIBUTE_READONLY from Chrome's Local State.
func UnlockLocalState(localStatePath string) error {
	if _, err := os.Stat(localStatePath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("файл Local State не найден: %s", localStatePath)
		}
		return fmt.Errorf("нет доступа к Local State: %w", err)
	}
	return setReadOnly(localStatePath, false)
}

// RestoreBackup clears Read-Only on Local State, restores it from Local State.gemini.bak,
// and removes the backup file.
func RestoreBackup(localStatePath string) (string, error) {
	backupPath := BackupPath(localStatePath)
	if _, err := os.Stat(backupPath); err != nil {
		if os.IsNotExist(err) {
			return backupPath, ErrBackupNotFound
		}
		return backupPath, fmt.Errorf("нет доступа к файлу бэкапа: %w", err)
	}

	// Clear Read-Only before overwriting Local State.
	if _, err := os.Stat(localStatePath); err == nil {
		if err := setReadOnly(localStatePath, false); err != nil {
			return backupPath, err
		}
	}

	data, err := os.ReadFile(backupPath)
	if err != nil {
		return backupPath, fmt.Errorf("не удалось прочитать файл бэкапа: %w", err)
	}

	if err := writeFileAtomic(localStatePath, data); err != nil {
		return backupPath, fmt.Errorf("не удалось восстановить Local State: %w", err)
	}

	if err := os.Remove(backupPath); err != nil {
		return backupPath, fmt.Errorf("Local State восстановлен, но не удалось удалить бэкап: %w", err)
	}

	return backupPath, nil
}

// FindChromeExecutable searches standard Windows installation locations for chrome.exe.
func FindChromeExecutable() (string, error) {
	var candidates []string

	if pf := os.Getenv("ProgramFiles"); pf != "" {
		candidates = append(candidates, filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"))
	}
	candidates = append(candidates, `C:\Program Files\Google\Chrome\Application\chrome.exe`)

	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		candidates = append(candidates, filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"))
	}
	candidates = append(candidates, `C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`)

	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"))
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, p := range candidates {
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if info, err := os.Stat(clean); err == nil && !info.IsDir() {
			return clean, nil
		}
	}

	if found, err := exec.LookPath("chrome.exe"); err == nil {
		return found, nil
	}

	return "", errors.New("не удалось найти chrome.exe по стандартным путям")
}

// LaunchChrome starts Google Chrome in the background with optional arguments.
func LaunchChrome(args ...string) (string, error) {
	exePath, err := FindChromeExecutable()
	if err != nil {
		return "", err
	}

	cmd := exec.Command(exePath, args...)
	if err := cmd.Start(); err != nil {
		return exePath, fmt.Errorf("не удалось запустить Chrome: %w", err)
	}

	return exePath, nil
}

// DesktopDir resolves the user's Desktop folder (supporting OneDrive redirection).
func DesktopDir() (string, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; [Environment]::GetFolderPath('Desktop')")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err == nil {
		dir := strings.TrimSpace(string(out))
		if dir != "" {
			return dir, nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("не удалось определить папку Рабочего стола: %w", err)
	}
	return filepath.Join(home, "Desktop"), nil
}

// CreateDesktopShortcut creates "Chrome (Gemini).lnk" on the user's Desktop with the given Chrome flags.
func CreateDesktopShortcut(chromeExe string, flags []string) (string, error) {
	desktopDir, err := DesktopDir()
	if err != nil {
		return "", err
	}

	lnkPath := filepath.Join(desktopDir, shortcutName)
	psScript := `
$WshShell = New-Object -ComObject WScript.Shell
$Shortcut = $WshShell.CreateShortcut($env:UNLOCKER_LNK_PATH)
$Shortcut.TargetPath = $env:UNLOCKER_TARGET_PATH
$Shortcut.Arguments = $env:UNLOCKER_ARGS
$Shortcut.WorkingDirectory = $env:UNLOCKER_WORKDIR
$Shortcut.IconLocation = "$($env:UNLOCKER_TARGET_PATH),0"
$Shortcut.Description = "Google Chrome (Gemini Unlocked)"
$Shortcut.Save()
`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(os.Environ(),
		"UNLOCKER_LNK_PATH="+lnkPath,
		"UNLOCKER_TARGET_PATH="+chromeExe,
		"UNLOCKER_ARGS="+strings.Join(flags, " "),
		"UNLOCKER_WORKDIR="+filepath.Dir(chromeExe),
	)

	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return lnkPath, fmt.Errorf("не удалось создать ярлык: %s", msg)
		}
		return lnkPath, fmt.Errorf("не удалось создать ярлык: %w", err)
	}

	return lnkPath, nil
}

// RemoveDesktopShortcut deletes "Chrome (Gemini).lnk" from the user's Desktop if present.
func RemoveDesktopShortcut() (removed bool, lnkPath string, err error) {
	desktopDir, err := DesktopDir()
	if err != nil {
		return false, "", err
	}

	lnkPath = filepath.Join(desktopDir, shortcutName)
	if _, err := os.Stat(lnkPath); err != nil {
		if os.IsNotExist(err) {
			return false, lnkPath, nil
		}
		return false, lnkPath, err
	}

	if err := os.Remove(lnkPath); err != nil {
		return false, lnkPath, fmt.Errorf("не удалось удалить ярлык %s: %w", shortcutName, err)
	}
	return true, lnkPath, nil
}

// writeFileAtomic writes data to a temporary file in the same directory and renames it into place.
func writeFileAtomic(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	tmpFile, err := os.CreateTemp(dir, "local-state-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	// Clear Read-Only on destination if it already exists to prevent Access Denied on rename.
	if _, err := os.Stat(dstPath); err == nil {
		_ = setReadOnly(dstPath, false)
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}

	cleanup = false
	return nil
}
