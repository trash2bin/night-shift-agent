// risk.go: теги риска действий, уровень риска плана, предусловия command и описание отката.
package planner

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Таблицы ниже — значения контракта (docs/contracts.md, «План и предпросмотр», теги риска),
// а не настройки конфига: словарь тегов и условия одинаковы для всех развёртываний.
var (
	configWriteRoots = []string{"/etc", "/lib/systemd/system", "/usr/lib/systemd/system"}
	restartVerbs     = map[string]bool{
		"start": true, "stop": true, "restart": true, "reload": true, "try-restart": true,
	}
	unitVerbs = map[string]bool{
		"start": true, "stop": true, "restart": true, "reload": true, "try-restart": true,
		"enable": true, "disable": true, "mask": true, "unmask": true,
	}
	packageVerbs = map[string]bool{"install": true, "remove": true, "upgrade": true}
)

func commandRiskTags(argv []string) []string {
	if len(argv) == 0 {
		return []string{}
	}
	switch path.Base(argv[0]) {
	case "systemctl":
		if sub, _, ok := systemctlInvocation(argv); ok && restartVerbs[sub] {
			return []string{"service_restart"}
		}
	case "apt", "apt-get", "yum", "dnf":
		if sub, ok := firstSubcommand(argv); ok && packageVerbs[sub] {
			return []string{"package_install"}
		}
	case "dpkg":
		for _, arg := range argv[1:] {
			if arg == "-i" || arg == "--install" {
				return []string{"package_install"}
			}
		}
	}
	return []string{}
}

func inferCommandPreconditions(argv []string) []domain.Precondition {
	if len(argv) == 0 || path.Base(argv[0]) != "systemctl" {
		return []domain.Precondition{}
	}
	sub, args, ok := systemctlInvocation(argv)
	if !ok || !unitVerbs[sub] {
		return []domain.Precondition{}
	}
	unit := firstPositional(args)
	if unit == "" {
		return []domain.Precondition{}
	}
	return []domain.Precondition{{Kind: "unit", Target: unit, Expected: target.ExpectedExists}}
}

// systemctlInvocation разбирает systemctl с флагами до подкоманды и возвращает её аргументы.
func systemctlInvocation(argv []string) (string, []string, bool) {
	if len(argv) < 2 || path.Base(argv[0]) != "systemctl" {
		return "", nil, false
	}
	for i, arg := range argv[1:] {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg, argv[i+2:], true
	}
	return "", nil, false
}

func firstSubcommand(argv []string) (string, bool) {
	sub := firstPositional(argv[1:])
	return sub, sub != ""
}

func firstPositional(args []string) string {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return arg
		}
	}
	return ""
}

func commandRollback(argv []string) string {
	if len(argv) >= 3 && path.Base(argv[0]) == "systemctl" {
		reverse := ""
		switch argv[1] {
		case "start":
			reverse = "stop"
		case "stop":
			reverse = "start"
		}
		if reverse != "" {
			return "reverse command: " + target.CommandLine([]string{argv[0], reverse, argv[2]})
		}
	}
	return "no automatic rollback: command actions are not reversed; propose a new plan"
}

func fileWriteRiskTags(filePath string, newFile, sensitive bool) []string {
	tags := make([]string, 0, 3)
	if newFile {
		tags = append(tags, "new_file")
	} else {
		tags = append(tags, "file_overwrite")
	}
	clean := filepath.Clean(filePath)
	for _, root := range configWriteRoots {
		if clean == root || strings.HasPrefix(clean, root+"/") {
			tags = append(tags, "config_write")
			break
		}
	}
	if sensitive {
		tags = append(tags, "secret_read")
	}
	return tags
}

func planRisk(actions []domain.Action) domain.Risk {
	risk := domain.RiskLow
	for _, action := range actions {
		for _, tag := range action.Preview.RiskTags {
			switch tag {
			case "service_restart", "data_write", "target_script", "executable_write", "secret_read":
				return domain.RiskHigh
			case "config_write", "file_overwrite", "new_file", "package_install":
				risk = domain.RiskMedium
			}
		}
	}
	return risk
}
