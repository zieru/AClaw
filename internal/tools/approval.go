package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// ---------------------------------------------------------------------------
// Deterministic dangerous bash command classifier
// ---------------------------------------------------------------------------

var (
	reEnvAssign      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	reSQLDanger      = regexp.MustCompile(`(?i)\b(drop|truncate)\s+(table|database|schema)\b`)
	reDeleteFromSQL  = regexp.MustCompile(`(?i)\bdelete\s+from\b`)
	reForkBomb       = regexp.MustCompile(`:\s*\(\s*\)\s*\{`)
	reSensitivePath  = regexp.MustCompile(`^(/(etc|usr|bin|sbin|boot|var|proc|sys|root|lib|lib64|opt)(/|$)|~/?\.ssh(/|$)|/root/\.ssh(/|$)|.*\.ssh/authorized_keys$)`)
	reSensitiveDev   = regexp.MustCompile(`^/dev/(sd|nvme|hd|vd|xvd|disk|loop|mapper)`)
	reRedirSensitive = regexp.MustCompile(`(?:^|[^>])>{1,2}\s*['"]?(/(?:etc|usr|bin|sbin|boot|var|proc|sys|root|lib|lib64|opt)(?:/|\b)|/dev/(?:sd|nvme|hd|vd|xvd|disk|loop|mapper)[^\s'"]*)`)
)

var dangerousBins = map[string]string{
	"rm":       "Penghapusan file/folder",
	"rmdir":    "Penghapusan folder",
	"unlink":   "Penghapusan file",
	"shred":    "Penghapusan file permanen",
	"mkfs":     "Format filesystem",
	"dd":       "Penulisan/konversi data mentah (dd)",
	"wipefs":   "Penghapusan signature filesystem",
	"fdisk":    "Modifikasi partisi disk",
	"sfdisk":   "Modifikasi partisi disk",
	"parted":   "Modifikasi partisi disk",
	"truncate": "Pemotongan/penghapusan isi file",
	"kill":     "Menghentikan proses",
	"pkill":    "Menghentikan proses",
	"killall":  "Menghentikan proses",
	"shutdown": "Mematikan/menjadwalkan shutdown server",
	"reboot":   "Reboot server",
	"poweroff": "Mematikan server",
	"halt":     "Mematikan server",
	"init":     "Mengubah runlevel sistem",
	"telinit":  "Mengubah runlevel sistem",
	"eval":     "Menjalankan perintah dinamis via eval",
}

var systemPkgManagers = map[string]bool{
	"apt": true, "apt-get": true, "aptitude": true,
	"yum": true, "dnf": true, "apk": true, "pacman": true, "zypper": true,
}

var shellInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
}

var scriptInterpreters = map[string]bool{
	"python": true, "python3": true, "node": true, "perl": true, "ruby": true, "php": true,
}

var destructiveCodeKeywords = []string{
	"rmtree", "os.remove", "os.unlink", "os.system", "os.rmdir", "shutil.",
	"subprocess", "child_process", "execsync", "spawnsync", "fs.rm", "fs.unlink",
	"rmsync", "rmdirsync", "unlinksync", "rm(", "unlink(", "remove(", "rmdir(",
	"exec(", "popen(", "system(",
}

var modifyingCommands = map[string]bool{
	"cp": true, "mv": true, "ln": true, "install": true, "tee": true,
	"chmod": true, "chown": true, "chgrp": true, "touch": true, "mkdir": true,
	"rsync": true, "scp": true,
}

// AnalyzeBashCommand deterministically classifies whether a shell command is dangerous
// and should require explicit user confirmation. Safe commands return dangerous=false.
func AnalyzeBashCommand(command string) (bool, []string) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return false, nil
	}

	var reasons []string
	seen := map[string]bool{}
	add := func(r string) {
		if r == "" || seen[r] {
			return
		}
		seen[r] = true
		reasons = append(reasons, r)
	}

	// Whole-command pattern checks (redirection writes to sensitive paths, SQL destruction, fork bomb).
	if match := reRedirSensitive.FindString(cmd); match != "" {
		add("Redirect/penulisan ke path sistem")
	}
	if reSQLDanger.MatchString(cmd) || reDeleteFromSQL.MatchString(cmd) {
		add("Perintah SQL destruktif (DROP/TRUNCATE/DELETE)")
	}
	if reForkBomb.MatchString(cmd) {
		add("Pola fork bomb")
	}

	// Analyze top-level segments and command substitutions recursively.
	segments := splitShellSegments(cmd)
	segments = append(segments, extractCommandSubstitutions(cmd)...)

	// Pre-scan segment command names for download-pipe-to-shell detection.
	segCmds := make([]string, len(segments))
	for i, seg := range segments {
		segCmds[i] = firstCommandName(seg)
	}

	for i, seg := range segments {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		for _, r := range analyzeShellSegment(seg, 0) {
			add(r)
		}
		// curl/wget piped to shell/script interpreter
		if (segCmds[i] == "curl" || segCmds[i] == "wget") && i+1 < len(segments) {
			next := segCmds[i+1]
			if shellInterpreters[next] || scriptInterpreters[next] {
				add("Mengunduh dan mengeksekusi kode dari internet")
			}
		}
	}

	return len(reasons) > 0, reasons
}

func analyzeShellSegment(seg string, depth int) []string {
	if depth > 4 {
		return nil
	}
	fields := shellFields(seg)
	if len(fields) == 0 {
		return nil
	}

	// Strip leading env assignments and wrapper commands (sudo, env, nice, timeout, etc).
	i := 0
	for i < len(fields) && reEnvAssign.MatchString(fields[i]) {
		i++
	}
	var reasons []string
	for i < len(fields) {
		base := filepath.Base(fields[i])
		switch base {
		case "sudo", "doas":
			reasons = append(reasons, "Penggunaan hak akses root (sudo/doas)")
			i = skipCommandOptions(fields, i+1, map[string]bool{"-u": true, "-g": true, "-p": true, "-C": true, "-h": true, "-U": true, "-r": true, "-t": true})
		case "env":
			i = skipCommandOptions(fields, i+1, map[string]bool{"-u": true, "-C": true, "-S": true})
			for i < len(fields) && reEnvAssign.MatchString(fields[i]) {
				i++
			}
		case "command", "builtin", "nohup", "setsid", "time", "exec":
			i = skipCommandOptions(fields, i+1, nil)
		case "nice":
			i = skipCommandOptions(fields, i+1, map[string]bool{"-n": true})
		case "timeout":
			i = skipCommandOptions(fields, i+1, map[string]bool{"-s": true, "-k": true})
			if i < len(fields) && !strings.HasPrefix(fields[i], "-") {
				i++ // duration
			}
		default:
			goto resolved
		}
	}
	return reasons

resolved:
	if i >= len(fields) {
		return reasons
	}
	cmd := filepath.Base(fields[i])
	args := fields[i+1:]

	// Shell builtins / dangerous bins.
	if r, ok := dangerousBins[cmd]; ok {
		// init/telinit read-only? keep dangerous.
		reasons = append(reasons, r)
	}
	if strings.HasPrefix(cmd, "mkfs.") {
		reasons = append(reasons, "Format filesystem")
	}

	switch {
	case cmd == "chmod" || cmd == "chown" || cmd == "chgrp":
		if hasShortFlag(args, "R") || hasLongFlag(args, "--recursive") || targetsSensitivePath(args) {
			reasons = append(reasons, fmt.Sprintf("Mengubah izin/kepemilikan secara rekursif atau pada path sistem (%s)", cmd))
		}
	case cmd == "systemctl" || cmd == "service":
		if !isSystemctlReadOnly(cmd, args) {
			reasons = append(reasons, "Mengubah layanan sistem (systemctl/service)")
		}
	case cmd == "crontab":
		if !(len(args) > 0 && (args[0] == "-l" || args[0] == "--list")) {
			reasons = append(reasons, "Mengubah jadwal cron sistem")
		}
	case systemPkgManagers[cmd]:
		reasons = append(reasons, "Manajemen paket sistem")
	case (cmd == "pip" || cmd == "pip3") && hasAnyArg(args, "install", "uninstall"):
		reasons = append(reasons, "Instalasi/penghapusan paket Python")
	case (cmd == "npm" || cmd == "yarn" || cmd == "pnpm") && hasAnyArg(args, "install", "i", "add", "remove", "uninstall"):
		reasons = append(reasons, "Instalasi/penghapusan paket Node")
	case cmd == "find":
		if hasAnyArg(args, "-delete", "-exec", "-execdir", "-ok", "-okdir") {
			reasons = append(reasons, "find dengan aksi destruktif (-delete/-exec)")
		}
	case cmd == "xargs":
		for _, a := range args {
			base := filepath.Base(a)
			if _, ok := dangerousBins[base]; ok || base == "chmod" || base == "chown" || base == "mv" || base == "cp" {
				reasons = append(reasons, "xargs menjalankan perintah destruktif")
				break
			}
		}
	case cmd == "sed":
		if hasAnyPrefixArg(args, "-i", "--in-place") {
			reasons = append(reasons, "Edit file in-place dengan sed -i")
		}
	case cmd == "git":
		if r := analyzeGitDanger(args); r != "" {
			reasons = append(reasons, r)
		}
	case cmd == "curl" || cmd == "wget":
		// Download-to-sensitive-path check
		for j, a := range args {
			if (a == "-o" || a == "-O" || a == "--output" || a == "--output-document") && j+1 < len(args) && isSensitivePath(args[j+1]) {
				reasons = append(reasons, "Mengunduh file ke path sistem")
			}
		}
	case shellInterpreters[cmd]:
		for j, a := range args {
			if a == "-c" || (strings.HasPrefix(a, "-") && strings.Contains(a, "c") && !strings.HasPrefix(a, "--")) && j+1 < len(args) {
				nested := args[j+1]
				if d, rs := AnalyzeBashCommand(nested); d {
					for _, r := range rs {
						reasons = append(reasons, r)
					}
				}
				break
			}
		}
	case scriptInterpreters[cmd]:
		for j, a := range args {
			if a == "-c" || a == "-e" {
				if j+1 < len(args) {
					code := strings.ToLower(args[j+1])
					for _, kw := range destructiveCodeKeywords {
						if strings.Contains(code, kw) {
							reasons = append(reasons, "Kode inline berpotensi destruktif")
							break
						}
					}
				}
				break
			}
		}
	}

	if modifyingCommands[cmd] && targetsSensitivePath(args) {
		reasons = append(reasons, "Menulis/mengubah path sistem")
	}

	// Strip duplicates while keeping order.
	uniq := reasons[:0]
	seen := map[string]bool{}
	for _, r := range reasons {
		if !seen[r] {
			seen[r] = true
			uniq = append(uniq, r)
		}
	}
	return uniq
}

func analyzeGitDanger(args []string) string {
	if len(args) == 0 {
		return ""
	}
	// find subcommand (skip global flags like -C path)
	sub := ""
	subIdx := -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		sub = a
		subIdx = i
		break
	}
	if subIdx < 0 {
		return ""
	}
	rest := args[subIdx+1:]
	switch sub {
	case "push":
		if hasAnyArg(rest, "--force", "-f", "--force-with-lease") || hasAnyPrefixArg(rest, "--force-with-lease") {
			return "Git push paksa (force push)"
		}
	case "reset":
		if hasAnyArg(rest, "--hard") {
			return "Git reset --hard (menghapus perubahan lokal)"
		}
	case "clean":
		if hasShortFlag(rest, "f") || hasAnyArg(rest, "--force") {
			return "Git clean (menghapus file untracked)"
		}
	case "branch":
		if hasAnyArg(rest, "-D", "-d", "--delete") {
			return "Menghapus branch Git"
		}
	case "checkout":
		if len(rest) >= 2 && rest[0] == "--" && rest[1] == "." {
			return "Membuang perubahan file lokal Git"
		}
	case "restore":
		if hasAnyArg(rest, ".") {
			return "Membuang perubahan file lokal Git"
		}
	}
	return ""
}

func isSystemctlReadOnly(cmd string, args []string) bool {
	var positional []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		positional = append(positional, a)
	}
	if len(positional) == 0 {
		return false
	}
	if cmd == "service" {
		// service <name> status
		return positional[len(positional)-1] == "status"
	}
	switch positional[0] {
	case "status", "show", "is-active", "is-enabled", "is-failed", "list-units", "list-unit-files", "cat":
		return true
	}
	return false
}

func hasShortFlag(args []string, flag string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			continue
		}
		if len(a) > 1 && a[0] == '-' {
			for _, ch := range a[1:] {
				if string(ch) == flag {
					return true
				}
			}
		}
	}
	return false
}

func hasLongFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

func hasAnyArg(args []string, needles ...string) bool {
	for _, a := range args {
		for _, n := range needles {
			if a == n {
				return true
			}
		}
	}
	return false
}

func hasAnyPrefixArg(args []string, prefixes ...string) bool {
	for _, a := range args {
		for _, p := range prefixes {
			if strings.HasPrefix(a, p) {
				return true
			}
		}
	}
	return false
}

func targetsSensitivePath(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if isSensitivePath(a) {
			return true
		}
	}
	return false
}

func isSensitivePath(p string) bool {
	p = strings.Trim(p, `'"`)
	if p == "" || p == "/" {
		return p == "/"
	}
	if reSensitivePath.MatchString(p) {
		return true
	}
	if reSensitiveDev.MatchString(p) {
		return true
	}
	return false
}

func skipCommandOptions(fields []string, i int, takesValue map[string]bool) int {
	for i < len(fields) {
		f := fields[i]
		if !strings.HasPrefix(f, "-") {
			break
		}
		if f == "--" {
			return i + 1
		}
		if takesValue != nil && takesValue[f] {
			i += 2
			continue
		}
		i++
	}
	return i
}

func firstCommandName(seg string) string {
	fields := shellFields(seg)
	i := 0
	for i < len(fields) && reEnvAssign.MatchString(fields[i]) {
		i++
	}
	for i < len(fields) {
		base := filepath.Base(fields[i])
		switch base {
		case "sudo", "doas":
			i = skipCommandOptions(fields, i+1, map[string]bool{"-u": true, "-g": true, "-p": true})
		case "env", "command", "builtin", "nohup", "setsid", "time", "exec", "nice", "timeout":
			i = skipCommandOptions(fields, i+1, nil)
		default:
			return base
		}
	}
	return ""
}

// splitShellSegments splits a command into top-level segments on ;, &&, ||, |, newline, and background &.
func splitShellSegments(cmd string) []string {
	var segs []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	depth := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segs = append(segs, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == '(' {
				depth++
				cur.WriteByte(ch)
				continue
			}
			if ch == ')' && depth > 0 {
				depth--
				cur.WriteByte(ch)
				continue
			}
			if depth == 0 {
				isSep := ch == ';' || ch == '\n' || ch == '|' || ch == '&'
				if ch == '&' && i+1 < len(cmd) && cmd[i+1] == '>' {
					isSep = false // part of 2>&1 / >&
				}
				if ch == '|' && i+1 < len(cmd) && cmd[i+1] == '&' {
					isSep = true
				}
				if isSep {
					flush()
					if (ch == '|' || ch == '&') && i+1 < len(cmd) && cmd[i+1] == ch {
						i++
					}
					continue
				}
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return segs
}

// extractCommandSubstitutions returns contents of $(...) and `...` substitutions for recursive analysis.
func extractCommandSubstitutions(cmd string) []string {
	var out []string
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle {
			continue
		}
		// Backtick substitution
		if ch == '`' {
			j := i + 1
			for j < len(cmd) && cmd[j] != '`' {
				if cmd[j] == '\\' {
					j++
				}
				j++
			}
			if j < len(cmd) {
				out = append(out, strings.TrimSpace(cmd[i+1:j]))
				i = j
				continue
			}
		}
		// $() substitution with depth tracking
		if ch == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
			depth := 1
			j := i + 2
			inS, inD, esc := false, false, false
			for j < len(cmd) && depth > 0 {
				c := cmd[j]
				if esc {
					esc = false
					j++
					continue
				}
				if c == '\\' && !inS {
					esc = true
					j++
					continue
				}
				if c == '\'' && !inD {
					inS = !inS
				} else if c == '"' && !inS {
					inD = !inD
				} else if !inS && !inD {
					if c == '(' {
						depth++
					} else if c == ')' {
						depth--
					}
				}
				j++
			}
			if depth == 0 {
				out = append(out, strings.TrimSpace(cmd[i+2:j-1]))
				i = j - 1
			}
		}
	}
	return out
}

// shellFields splits a single shell segment into fields, honoring single/double quotes and backslash escapes.
func shellFields(s string) []string {
	var fields []string
	var cur strings.Builder
	hasToken := false
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		if hasToken {
			fields = append(fields, cur.String())
			cur.Reset()
			hasToken = false
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			hasToken = true
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t') {
			flush()
			continue
		}
		cur.WriteByte(ch)
		hasToken = true
	}
	flush()
	return fields
}

// ---------------------------------------------------------------------------
// Approval gate
// ---------------------------------------------------------------------------

// gateBashApproval runs before bash_exec execution. It returns a non-nil error when execution must be blocked.
func gateBashApproval(ctx context.Context, args map[string]interface{}) error {
	if IsApprovalDisabled(ctx) {
		return nil
	}
	cmdStr, _ := args["command"].(string)
	dangerous, reasons := AnalyzeBashCommand(cmdStr)
	if !dangerous {
		return nil
	}

	prompter := GetApprovalPrompter(ctx)
	if prompter == nil {
		return fmt.Errorf("⛔ perintah diblokir: terdeteksi berisiko (%s) dan butuh konfirmasi, tetapi dialog konfirmasi tidak tersedia di channel ini", strings.Join(reasons, "; "))
	}

	sum := sha256.Sum256([]byte(cmdStr))
	req := ApprovalRequest{
		Tool:     "bash_exec",
		Action:   strings.Join(reasons, "; "),
		Detail:   cmdStr,
		Risk:     "tinggi",
		ArgsHash: hex.EncodeToString(sum[:]),
	}

	decision, err := prompter.PromptApproval(ctx, req)
	if err != nil {
		return fmt.Errorf("konfirmasi tidak selesai: %w — perintah tidak dijalankan", err)
	}
	if decision != ApprovalOnce && decision != ApprovalAlways {
		return fmt.Errorf("konfirmasi ditolak pengguna — perintah tidak dijalankan")
	}
	return nil
}
