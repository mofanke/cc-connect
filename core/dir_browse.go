package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// dirBrowsePageSize is the max sub-directories shown per browse page.
const dirBrowsePageSize = 20

// listSubDirs returns the names of visible (non-hidden) sub-directories of dir, sorted.
func listSubDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		isDir := ent.IsDir()
		if !isDir && ent.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, ent.Name())); err == nil && fi.IsDir() {
				isDir = true
			}
		}
		if isDir {
			names = append(names, ent.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// resolveBrowsePath turns user input into an absolute directory path.
// Empty input means the agent's current work dir.
func (e *Engine) resolveBrowsePath(sessionKey, raw string) string {
	raw = strings.TrimSpace(raw)
	base := ""
	if agent, _ := e.sessionContextForKey(sessionKey); agent != nil {
		if sw, ok := agent.(WorkDirSwitcher); ok {
			base = sw.GetWorkDir()
		}
	}
	if base == "" {
		base, _ = os.Getwd()
	}
	if raw == "" {
		return base
	}
	p := filepath.Clean(raw)
	if strings.HasPrefix(raw, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(raw, "~"))
		}
	} else if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p
}

// renderDirBrowseCard renders a card listing sub-directories of path.
func (e *Engine) renderDirBrowseCard(sessionKey, path string, page int) *Card {
	path = e.resolveBrowsePath(sessionKey, path)
	cb := NewCard().Title(e.i18n.T(MsgDirBrowseTitle), "turquoise")
	cb.Markdown(e.i18n.Tf(MsgDirBrowseCurrent, path))

	names, err := listSubDirs(path)
	if err != nil {
		cb.Note(err.Error())
	}
	total := len(names)
	totalPages := 1
	if total > 0 {
		totalPages = (total + dirBrowsePageSize - 1) / dirBrowsePageSize
	}
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * dirBrowsePageSize
	end := min(start+dirBrowsePageSize, total)

	if total == 0 && err == nil {
		cb.Note(e.i18n.T(MsgDirBrowseEmpty))
	}
	for i := start; i < end; i++ {
		cb.ListItemBtn(
			"📁 "+dirCardTruncPath(names[i]),
			e.i18n.T(MsgDirBrowseEnter),
			"default",
			fmt.Sprintf("nav:/dir browse 1 %s", filepath.Join(path, names[i])),
		)
	}

	row := []CardButton{PrimaryBtn(e.i18n.T(MsgDirBrowseSelect), "act:/dir pick "+path)}
	if parent := filepath.Dir(path); parent != path {
		row = append(row, DefaultBtn(e.i18n.T(MsgDirBrowseUp), "nav:/dir browse 1 "+parent))
	}
	cb.Buttons(row...)

	var nav []CardButton
	if page > 1 {
		nav = append(nav, e.cardPrevButton(fmt.Sprintf("nav:/dir browse %d %s", page-1, path)))
	}
	nav = append(nav, DefaultBtn(e.i18n.T(MsgDirBrowseHistory), "nav:/dir"))
	if page < totalPages {
		nav = append(nav, e.cardNextButton(fmt.Sprintf("nav:/dir browse %d %s", page+1, path)))
	}
	cb.Buttons(nav...)
	if totalPages > 1 {
		cb.Note(fmt.Sprintf(e.i18n.T(MsgDirCardPageHint), page, totalPages))
	}
	return cb.Build()
}

// parseDirBrowseArgs parses "<page> <path>" from a card callback.
func parseDirBrowseArgs(s string) (page int, path string) {
	page = 1
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, ' '); i > 0 {
		if n, err := strconv.Atoi(s[:i]); err == nil {
			return n, strings.TrimSpace(s[i+1:])
		}
	}
	return page, s
}

// cmdDirBrowseText handles "/dir browse ..." for platforms without cards.
// Forms: browse [path] | browse <N> (enter Nth sub-dir) | browse 0 / .. (parent) | browse ok (select).
func (e *Engine) cmdDirBrowseText(p Platform, msg *Message, args []string) {
	key := msg.SessionKey
	arg := strings.TrimSpace(strings.Join(args, " "))
	cur := ""
	if v, ok := e.dirBrowseState.Load(key); ok {
		cur, _ = v.(string)
	}

	switch {
	case strings.EqualFold(arg, "ok"):
		if cur == "" {
			cur = e.resolveBrowsePath(key, "")
		}
		agent, sessions, ik, err := e.commandContext(p, msg)
		if err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
			return
		}
		errMsg, okMsg := e.dirApply(agent, sessions, ik, key, []string{cur})
		if errMsg != "" {
			e.reply(p, msg.ReplyCtx, errMsg)
			return
		}
		e.dirBrowseState.Delete(key)
		e.reply(p, msg.ReplyCtx, okMsg)
		return
	case arg == "..":
		cur = filepath.Dir(e.resolveBrowsePath(key, cur))
	case arg == "0":
		cur = filepath.Dir(e.resolveBrowsePath(key, cur))
	default:
		if n, err := strconv.Atoi(arg); err == nil && n > 0 && cur != "" {
			names, _ := listSubDirs(cur)
			if n > len(names) {
				e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgDirInvalidIndex, n))
				return
			}
			cur = filepath.Join(cur, names[n-1])
		} else {
			cur = e.resolveBrowsePath(key, arg)
		}
	}

	names, err := listSubDirs(cur)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgDirInvalidPath, cur))
		return
	}
	e.dirBrowseState.Store(key, cur)

	var sb strings.Builder
	sb.WriteString(e.i18n.Tf(MsgDirBrowseCurrent, cur))
	if len(names) == 0 {
		sb.WriteString("\n\n" + e.i18n.T(MsgDirBrowseEmpty))
	}
	for i, n := range names {
		if i >= 50 {
			sb.WriteString(fmt.Sprintf("\n  … (+%d)", len(names)-i))
			break
		}
		sb.WriteString(fmt.Sprintf("\n  %d. 📁 %s", i+1, n))
	}
	sb.WriteString("\n\n" + e.i18n.T(MsgDirBrowseTextHint))
	e.reply(p, msg.ReplyCtx, sb.String())
}
