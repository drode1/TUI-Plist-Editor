package launchd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

const (
	missingDomain  = commandExit(112)
	missingService = commandExit(113)
	launchctl      = "/bin/launchctl"
	sudo           = "/usr/bin/sudo"
)

type commandRunner func(ctx context.Context, capture bool, path string, args ...string) ([]byte, error)
type commandExit int

func (e commandExit) Error() string { return fmt.Sprintf("код завершения %d", int(e)) }

func runCommand(ctx context.Context, capture bool, path string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	var out bytes.Buffer
	if capture {
		cmd.Stdout = &out
	}
	// Command errors and stderr may contain arbitrary plist values or terminal controls.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code := commandExit(exit.ExitCode())
			return nil, locale.Errorf("exit code %d%.0s", "код завершения %d%.0s", int(code), code)
		}
		return nil, locale.Errorf("could not start %s", "не удалось запустить %s", path)
	}
	return out.Bytes(), nil
}

func (m *Manager) systemCommand(ctx context.Context, scope job.Scope, capture bool, path string, args ...string) ([]byte, error) {
	if scope == job.UserAgent {
		return m.run(ctx, capture, path, args...)
	}
	privileged := make([]string, 2, len(args)+2)
	privileged[0] = "-n"
	privileged[1] = path
	out, err := m.run(ctx, capture, sudo, append(privileged, args...)...)
	if err != nil {
		return nil, locale.Errorf("sudo -n %s: %s", "sudo -n %s: %s", path, err)
	}
	return out, nil
}

func (m *Manager) domains(ctx context.Context, scope job.Scope) ([]string, error) {
	switch scope {
	case job.Daemon:
		return []string{"system"}, nil
	case job.UserAgent:
		domain := "gui/" + strconv.Itoa(m.uid)
		active, err := m.activeGUI(ctx, scope, domain)
		if err != nil || !active {
			return nil, err
		}
		return []string{domain}, nil
	default:
		out, err := m.run(ctx, true, "/bin/ps", "-axo", "ruid=,uid=")
		if err != nil {
			return nil, locale.Errorf("could not get process UIDs using ps: %s", "не удалось получить UID процессов через ps: %s", err)
		}
		uids, err := processUIDs(out)
		if err != nil {
			return nil, err
		}
		domains := make([]string, 0, len(uids))
		for _, uid := range uids {
			domain := "gui/" + strconv.FormatUint(uint64(uid), 10)
			active, err := m.activeGUI(ctx, scope, domain)
			if err != nil {
				return nil, err
			}
			if active {
				domains = append(domains, domain)
			}
		}
		return domains, nil
	}
}

func processUIDs(out []byte) ([]uint32, error) {
	seen := make(map[uint32]struct{})
	row := 0
	for line := range bytes.SplitSeq(out, []byte{'\n'}) {
		row++
		count := 0
		for field := range bytes.FieldsSeq(line) {
			count++
			if count > 2 {
				return nil, locale.Errorf("unexpected ps format on line %d", "неожиданный формат ps в строке %d", row)
			}
			uid, err := strconv.ParseUint(string(field), 10, 32)
			if err != nil || uid == 1<<32-1 {
				return nil, locale.Errorf("unexpected UID in ps output on line %d", "неожиданный UID в выводе ps в строке %d", row)
			}
			seen[uint32(uid)] = struct{}{}
		}
		if count == 1 {
			return nil, locale.Errorf("unexpected ps format on line %d", "неожиданный формат ps в строке %d", row)
		}
	}
	uids := make([]uint32, 0, len(seen))
	for uid := range seen {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	return uids, nil
}

func (m *Manager) activeGUI(ctx context.Context, scope job.Scope, domain string) (bool, error) {
	_, err := m.systemCommand(ctx, scope, false, launchctl, "print", domain)
	if errors.Is(err, missingDomain) {
		return false, nil
	}
	if err != nil {
		return false, locale.Errorf("checking domain %q: %s", "проверка домена %q: %s", domain, err)
	}
	return true, nil
}

func (m *Manager) loaded(ctx context.Context, cfg job.Config, domain, target string, ownsFile bool) (bool, error) {
	service := domain + "/" + cfg.Job.Label
	out, err := m.systemCommand(ctx, cfg.Scope, true, launchctl, "print", service)
	if errors.Is(err, missingService) || (domain != "system" && errors.Is(err, missingDomain)) {
		return false, nil
	}
	if err != nil {
		return false, locale.Errorf("checking job %q: %s", "проверка задания %q: %s", service, err)
	}
	if !ownsFile || !printedFrom(out, service, target) {
		return false, locale.Errorf("ownership of loaded job %q is not confirmed by file %q", "принадлежность загруженного задания %q не подтверждена файлом %q", service, target)
	}
	return true, nil
}

// Only the header and source path at the beginning of the record are trusted.
// Paths or path-like strings inside printed job contents are not ownership evidence.
func printedFrom(out []byte, service, target string) bool {
	header, body, ok := bytes.Cut(out, []byte{'\n'})
	if !ok || string(header) != service+" = {" || !bytes.HasSuffix(body, []byte("\n}\n")) {
		return false
	}
	line, rest, ok := bytes.Cut(body, []byte{'\n'})
	if count, hasCount := bytes.CutPrefix(line, []byte("\tactive count = ")); hasCount {
		if _, err := strconv.ParseUint(string(count), 10, 64); err != nil {
			return false
		}
		line, rest, ok = bytes.Cut(rest, []byte{'\n'})
	}
	return ok && string(line) == "\tpath = "+target && !bytes.Contains(rest, []byte("\n\tpath =")) && !bytes.HasPrefix(rest, []byte("\tpath ="))
}

func (m *Manager) bootout(ctx context.Context, cfg job.Config, domain, target string) error {
	present, err := m.loaded(ctx, cfg, domain, target, true)
	if err != nil || !present {
		return err
	}
	service := domain + "/" + cfg.Job.Label
	if _, err := m.systemCommand(ctx, cfg.Scope, false, launchctl, "bootout", service); err != nil {
		// A service can disappear between the ownership check and bootout.
		present, probeErr := m.loaded(ctx, cfg, domain, target, true)
		if probeErr == nil && !present {
			return nil
		}
		return locale.Errorf("unloading job %q was not confirmed: %s", "выгрузка задания %q не подтверждена: %s", service, errors.Join(err, probeErr))
	}
	return nil
}

func (m *Manager) bootstrap(ctx context.Context, scope job.Scope, domain, target string) error {
	_, err := m.systemCommand(ctx, scope, false, launchctl, "bootstrap", domain, target)
	if err == nil {
		return nil
	}
	if scope != job.Daemon && ctx.Err() == nil {
		active, probeErr := m.activeGUI(ctx, scope, domain)
		if probeErr == nil && !active {
			return nil
		}
		err = errors.Join(err, probeErr)
	}
	return locale.Errorf("loading plist %q into domain %q: %s", "загрузка plist %q в домен %q: %s", target, domain, err)
}
