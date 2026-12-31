package codex

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

type sessionWriter struct {
	pid    int
	ticket string
	count  int
}

type writerLockLocation struct {
	major uint64
	minor uint64
	inode uint64
}

func (a *Agent) inspectPrivateSessionWriter(id string) (sessionWriter, error) {
	threadID, err := uuid.Parse(id)
	if err != nil || threadID.String() != id {
		return sessionWriter{}, fmt.Errorf("invalid Codex thread ID")
	}
	a.mu.RLock()
	configuredHome, url := a.codexHome, a.appServerURL
	a.mu.RUnlock()
	if url != "" {
		return sessionWriter{}, nil
	}
	home := resolveCodexHomeDir(configuredHome)
	if home == "" {
		return sessionWriter{}, fmt.Errorf("resolve Codex home")
	}
	locks, err := filepath.Glob(filepath.Join(home, "thread-writer-locks", "*.lock"))
	if err != nil {
		return sessionWriter{}, fmt.Errorf("list Codex thread locks: %w", err)
	}
	names := make(map[writerLockLocation]string, len(locks))
	for _, lock := range locks {
		var stat unix.Stat_t
		if err := unix.Lstat(lock, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG {
			continue
		}
		names[writerLockLocation{uint64(unix.Major(uint64(stat.Dev))), uint64(unix.Minor(uint64(stat.Dev))), stat.Ino}] = filepath.Base(lock)
	}
	owners, err := linuxSessionLockOwners(names)
	if err != nil {
		return sessionWriter{}, err
	}
	pid := owners[id+".lock"]
	if pid <= 1 {
		return sessionWriter{}, nil
	}
	start, err := standaloneWriterStart(pid)
	if err != nil {
		return sessionWriter{}, err
	}
	var affected []string
	for name, owner := range owners {
		if owner == pid {
			affected = append(affected, name)
		}
	}
	sort.Strings(affected)
	sum := sha256.Sum256(fmt.Appendf(nil, "%d/%s/%s", pid, start, strings.Join(affected, "/")))
	return sessionWriter{pid: pid, ticket: fmt.Sprintf("%x", sum[:16]), count: len(affected)}, nil
}

func linuxSessionLockOwners(names map[writerLockLocation]string) (map[string]int, error) {
	file, err := os.Open("/proc/locks")
	if err != nil {
		return nil, fmt.Errorf("read Linux writer locks: %w", err)
	}
	defer file.Close()
	owners := make(map[string]int)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 6 || fields[1] != "FLOCK" || fields[3] != "WRITE" {
			continue
		}
		var key writerLockLocation
		if _, err := fmt.Sscanf(fields[5], "%x:%x:%d", &key.major, &key.minor, &key.inode); err != nil {
			continue
		}
		if name := names[key]; name != "" {
			pid, err := strconv.Atoi(fields[4])
			if err == nil {
				owners[name] = pid
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan Linux writer locks: %w", err)
	}
	return owners, nil
}

func standaloneWriterStart(pid int) (string, error) {
	proc := fmt.Sprintf("/proc/%d", pid)
	var stat unix.Stat_t
	if err := unix.Stat(proc, &stat); err != nil {
		return "", fmt.Errorf("inspect Codex writer: %w", err)
	}
	cgroup, groupErr := os.ReadFile(proc + "/cgroup")
	self, selfErr := os.ReadFile("/proc/self/cgroup")
	binary, binaryErr := os.Readlink(proc + "/exe")
	if stat.Uid != uint32(os.Geteuid()) || pid == os.Getpid() || groupErr != nil || selfErr != nil || binaryErr != nil ||
		string(cgroup) == string(self) || strings.Contains(string(cgroup), "/cc-connect.service") || filepath.Base(binary) != "codex" {
		return "", fmt.Errorf("writer is not a verified standalone Codex process")
	}
	data, err := os.ReadFile(proc + "/stat")
	if err != nil {
		return "", fmt.Errorf("read Codex writer start time: %w", err)
	}
	_, fields, ok := strings.Cut(string(data), ") ")
	if !ok || len(strings.Fields(fields)) <= 19 {
		return "", fmt.Errorf("invalid Codex writer identity")
	}
	return strings.Fields(fields)[19], nil
}

func (a *Agent) PrivateSessionWriterImpact(id string) (string, int, error) {
	writer, err := a.inspectPrivateSessionWriter(id)
	return writer.ticket, writer.count, err
}

func (a *Agent) StopPrivateSessionWriter(ctx context.Context, id, ticket string) error {
	writer, err := a.inspectPrivateSessionWriter(id)
	if err != nil {
		return err
	}
	if writer.ticket == "" || writer.ticket != ticket {
		return fmt.Errorf("Codex writer or affected sessions changed")
	}
	fd, err := unix.PidfdOpen(writer.pid, 0)
	if err != nil {
		return fmt.Errorf("open Codex writer process: %w", err)
	}
	defer unix.Close(fd)
	current, err := a.inspectPrivateSessionWriter(id)
	if err != nil || current != writer {
		return fmt.Errorf("Codex writer or affected sessions changed before stop")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("stop Codex writer: %w", err)
	}

	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		busy, err := a.PrivateSessionWriterBusy(id)
		if err != nil || !busy {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return fmt.Errorf("Codex writer did not release the session")
		case <-ticker.C:
		}
	}
}
