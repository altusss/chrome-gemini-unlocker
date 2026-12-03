//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	netCheckTimeout = 3 * time.Second
	windowsUSNation = "244"
)

// GeoInfo contains minimal IP geolocation info returned by public endpoints.
type GeoInfo struct {
	Country string
	IP      string
}

type geoResponse struct {
	Country string `json:"country"`
	IP      string `json:"ip"`
}

// CheckIPRegion performs a short, non-blocking (3s timeout) HTTP lookup
// to determine the current outbound country code.
func CheckIPRegion() (GeoInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), netCheckTimeout)
	defer cancel()

	endpoints := []string{
		"https://ipinfo.io/json",
		"https://api.country.is/",
	}

	client := &http.Client{
		Timeout: netCheckTimeout,
	}

	var lastErr error
	for _, url := range endpoints {
		if ctx.Err() != nil {
			break
		}
		info, err := fetchGeo(ctx, client, url)
		if err == nil && info.Country != "" {
			return info, nil
		}
		lastErr = err
	}

	if lastErr == nil {
		lastErr = errors.New("не удалось получить код страны")
	}
	return GeoInfo{}, lastErr
}

func fetchGeo(ctx context.Context, client *http.Client, url string) (GeoInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return GeoInfo{}, err
	}
	req.Header.Set("User-Agent", "chrome-gemini-unlocker/2.0")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return GeoInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return GeoInfo{}, errors.New(resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return GeoInfo{}, err
	}

	var parsed geoResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return GeoInfo{}, err
	}

	return GeoInfo{
		Country: strings.ToUpper(strings.TrimSpace(parsed.Country)),
		IP:      strings.TrimSpace(parsed.IP),
	}, nil
}

// CheckWindowsRegion reads HKCU\Control Panel\International\Geo\Nation.
// Returns the raw nation code and whether it corresponds to United States ("244").
func CheckWindowsRegion() (nation string, isUS bool, err error) {
	subkeyPtr, err := syscall.UTF16PtrFromString(`Control Panel\International\Geo`)
	if err != nil {
		return "", false, err
	}

	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subkeyPtr, 0, syscall.KEY_READ, &key); err != nil {
		return "", false, err
	}
	defer syscall.RegCloseKey(key)

	valuePtr, err := syscall.UTF16PtrFromString("Nation")
	if err != nil {
		return "", false, err
	}

	var valType uint32
	var bufLen uint32
	if err := syscall.RegQueryValueEx(key, valuePtr, nil, &valType, nil, &bufLen); err != nil {
		return "", false, err
	}
	if bufLen == 0 {
		return "", false, errors.New("пустое значение Nation в реестре")
	}

	buf := make([]uint16, (bufLen+1)/2)
	if err := syscall.RegQueryValueEx(key, valuePtr, nil, &valType, (*byte)(unsafe.Pointer(&buf[0])), &bufLen); err != nil {
		return "", false, err
	}

	nation = strings.TrimSpace(syscall.UTF16ToString(buf))
	return nation, nation == windowsUSNation, nil
}
