//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const appVersion = "v2.0.0"

func main() {
	InitConsole()

	applyFlag := flag.Bool("apply", false, "Применить патч (стандартный режим)")
	nuclearFlag := flag.Bool("nuclear", false, "Применить патч (агрессивный режим с --glic-automation)")
	unlockFileFlag := flag.Bool("unlock-file", false, "Снять только атрибут «Только чтение» с Local State")
	rollbackFlag := flag.Bool("rollback", false, "Полный откат изменений (восстановить из бэкапа)")
	versionFlag := flag.Bool("version", false, "Показать версию утилиты")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("chrome-gemini-unlocker %s\n", appVersion)
		return
	}

	PrintHeader(appVersion)

	wantApply := *applyFlag || *nuclearFlag
	actions := 0
	if wantApply {
		actions++
	}
	if *unlockFileFlag {
		actions++
	}
	if *rollbackFlag {
		actions++
	}
	if actions > 1 {
		PrintError("Укажите только одно действие: --apply/--nuclear, --unlock-file или --rollback.")
		WaitForEnter()
		os.Exit(1)
	}

	var exitCode int
	switch {
	case wantApply:
		exitCode = runApply(*nuclearFlag)
	case *unlockFileFlag:
		exitCode = runUnlockFile()
	case *rollbackFlag:
		exitCode = runRollback()
	default:
		exitCode = runInteractiveMenu()
	}

	if exitCode != -1 {
		WaitForEnter()
	}
	if exitCode > 0 {
		os.Exit(exitCode)
	}
}

func runInteractiveMenu() int {
	for {
		choice := PrintMenu()
		switch choice {
		case "1":
			return runApply(false)
		case "2":
			return runApply(true)
		case "3":
			return runUnlockFile()
		case "4":
			return runRollback()
		case "0", "q", "Q":
			return -1
		default:
			PrintWarning("Неверный выбор. Введите 1, 2, 3, 4 или 0.")
			fmt.Println()
		}
	}
}

func runApply(nuclear bool) int {
	const totalSteps = 6
	if nuclear {
		PrintSection("НАСТРОЙКА CHROME (АГРЕССИВНЫЙ РЕЖИМ)")
	} else {
		PrintSection("НАСТРОЙКА CHROME")
	}

	// Step 1: Close Chrome
	step1 := StartStep(1, totalSteps, "Завершение процессов Chrome")
	wasRunning, err := CloseChromeProcesses()
	if err != nil {
		step1.Fail(err)
		return 1
	}
	step1.Success()
	if !wasRunning {
		PrintSubOK("Процессы Chrome не были запущены")
	}

	// Step 2: Locate Local State & create backup
	step2 := StartStep(2, totalSteps, "Резервная копия Local State")
	localStatePath, err := LocalStatePath()
	if err != nil {
		step2.Fail(err)
		return 1
	}
	backupPath, created, err := EnsureBackup(localStatePath)
	if err != nil {
		step2.Fail(err)
		return 1
	}
	step2.Success()
	if created {
		PrintSubKV("Бэкап сохранён", filepath.Base(backupPath))
	} else {
		PrintSubKV("Бэкап уже существует (сохранён оригинал)", filepath.Base(backupPath))
	}

	// Step 3: Patch Local State JSON & set Read-Only
	step3 := StartStep(3, totalSteps, "Патч Local State (en-US / us / Glic) и Read-Only")
	patchRes, err := PatchLocalState(localStatePath)
	if err != nil {
		step3.Fail(err)
		return 1
	}
	step3.Success()
	PrintSubKV("variations_country", patchRes.VariationsCountry)
	if patchRes.ConsistencyVersion != "" {
		PrintSubKV("variations_permanent_consistency_country", fmt.Sprintf("%s (%s)", patchRes.ConsistencyCountry, patchRes.ConsistencyVersion))
	} else {
		PrintSubKV("variations_permanent_consistency_country", patchRes.ConsistencyCountry)
	}
	PrintSubKV("intl.app_locale", patchRes.AppLocale)
	PrintSubKV("is_glic_eligible", fmt.Sprintf("true (профилей: %d, флагов: %d)", patchRes.GlicProfilesPatched, patchRes.GlicFlagsPatched))
	PrintSubKV("Атрибут Read-Only", "установлен на Local State")

	// Step 4: Create Desktop shortcut with bypass flags
	flags := ChromeLaunchFlags(nuclear)
	step4 := StartStep(4, totalSteps, "Создание ярлыка на Рабочем столе")
	chromeExe, err := FindChromeExecutable()
	if err != nil {
		step4.Fail(err)
		return 1
	}
	lnkPath, err := CreateDesktopShortcut(chromeExe, flags)
	if err != nil {
		step4.Fail(err)
		return 1
	}
	step4.Success()
	PrintSubKV("Ярлык создан", filepath.Base(lnkPath))
	PrintSubKV("Флаги запуска", strings.Join(flags, " "))

	// Step 5: Non-blocking IP & Windows region checks
	step5 := StartStep(5, totalSteps, "Проверка IP и региона Windows")
	geo, geoErr := CheckIPRegion()
	winNation, winIsUS, winErr := CheckWindowsRegion()
	step5.Success()
	if geoErr != nil {
		PrintSubWarning("Не удалось определить регион IP. Для работы панели включи системный VPN (TUN-режим) на США (не расширение в браузере).")
	} else if geo.Country != "US" {
		PrintSubWarning(fmt.Sprintf("Текущий IP не из США (%s). Для работы панели включи системный VPN (TUN-режим) на США (не расширение в браузере).", geo.Country))
	} else {
		PrintSubKV("Регион IP", "US")
	}

	if winErr != nil {
		PrintSubWarning("Не удалось определить регион Windows. Если панель всё равно заблокирована, переключи страну в Параметрах Windows → Время и язык → Язык и регион.")
	} else if !winIsUS {
		PrintSubWarning(fmt.Sprintf("Регион Windows не США (код %s). Если панель всё равно заблокирована, переключи страну в Параметрах Windows → Время и язык → Язык и регион.", winNation))
	} else {
		PrintSubKV("Регион Windows", "США (244)")
	}

	// Step 6: Launch Google Chrome with bypass flags
	step6 := StartStep(6, totalSteps, "Запуск Google Chrome с обходными флагами")
	if _, err := LaunchChrome(flags...); err != nil {
		step6.Fail(err)
		return 1
	}
	step6.Success()

	PrintSuccess("Готово! Для последующих запусков используй ярлык «Chrome (Gemini)» на Рабочем столе.")
	return 0
}

func runUnlockFile() int {
	const totalSteps = 1
	PrintSection("СНЯТИЕ БЛОКИРОВКИ LOCAL STATE")

	step1 := StartStep(1, totalSteps, "Снятие атрибута «Только чтение» с Local State")
	localStatePath, err := LocalStatePath()
	if err != nil {
		step1.Fail(err)
		return 1
	}
	if err := UnlockLocalState(localStatePath); err != nil {
		step1.Fail(err)
		return 1
	}
	step1.Success()
	PrintSubOK("Атрибут FILE_ATTRIBUTE_READONLY снят")
	PrintSuccess("Готово! Теперь можно изменять настройки в chrome://flags.")
	return 0
}

func runRollback() int {
	const totalSteps = 5
	PrintSection("ОТКАТ ИЗМЕНЕНИЙ CHROME")

	// Step 1: Close Chrome
	step1 := StartStep(1, totalSteps, "Завершение процессов Chrome")
	wasRunning, err := CloseChromeProcesses()
	if err != nil {
		step1.Fail(err)
		return 1
	}
	step1.Success()
	if !wasRunning {
		PrintSubOK("Процессы Chrome не были запущены")
	}

	// Step 2: Remove Read-Only attribute & verify backup
	step2 := StartStep(2, totalSteps, "Снятие Read-Only и проверка бэкапа")
	localStatePath, err := LocalStatePath()
	if err != nil {
		step2.Fail(err)
		return 1
	}
	if _, statErr := os.Stat(localStatePath); statErr == nil {
		if err := setReadOnly(localStatePath, false); err != nil {
			step2.Fail(err)
			return 1
		}
	}
	backupPath := BackupPath(localStatePath)
	if _, err := os.Stat(backupPath); err != nil {
		if os.IsNotExist(err) {
			step2.Fail(ErrBackupNotFound)
			return 0
		}
		step2.Fail(fmt.Errorf("нет доступа к файлу бэкапа: %w", err))
		return 1
	}
	step2.Success()
	PrintSubOK("Атрибут Read-Only снят с Local State")
	PrintSubKV("Найден бэкап", filepath.Base(backupPath))

	// Step 3: Restore Local State & remove backup
	step3 := StartStep(3, totalSteps, "Восстановление оригинального Local State")
	if _, err := RestoreBackup(localStatePath); err != nil {
		if errors.Is(err, ErrBackupNotFound) {
			step3.Fail(ErrBackupNotFound)
			return 0
		}
		step3.Fail(err)
		return 1
	}
	step3.Success()
	PrintSubOK("Оригинальный Local State восстановлен")
	PrintSubOK("Файл бэкапа удалён")

	// Step 4: Remove Desktop shortcut if it exists
	step4 := StartStep(4, totalSteps, "Удаление ярлыка Chrome (Gemini).lnk")
	removed, _, err := RemoveDesktopShortcut()
	if err != nil {
		step4.Fail(err)
		return 1
	}
	step4.Success()
	if removed {
		PrintSubKV("Ярлык удалён", shortcutName)
	} else {
		PrintSubOK("Ярлык на Рабочем столе не найден (уже удалён)")
	}

	// Step 5: Launch standard Google Chrome without bypass flags
	step5 := StartStep(5, totalSteps, "Запуск обычного Google Chrome")
	if _, err := LaunchChrome(); err != nil {
		step5.Fail(err)
		return 1
	}
	step5.Success()

	PrintSuccess("Откат успешно выполнен! Исходные настройки Chrome восстановлены.")
	return 0
}
