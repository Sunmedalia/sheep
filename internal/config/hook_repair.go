package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RepairExternalHookBinaries only retargets existing standalone commands.
// Reinstalling would also enable missing events and replace custom settings.
func RepairExternalHookBinaries(root string) error {
	bin, ok := ResolveDodoBinary("")
	if !ok {
		return nil
	}
	var failures []error
	for _, project := range []bool{false, true} {
		if project && root == "" {
			continue
		}
		for _, agent := range HookableHarnessIDs() {
			path, err := ExternalHookSettingsPath(agent, project, root, "")
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if project {
				// A checkout must not redirect automatic edits outside its tree.
				target, err := filepath.EvalSymlinks(path)
				if err != nil {
					continue
				}
				base, err := filepath.EvalSymlinks(root)
				if err != nil {
					continue
				}
				rel, err := filepath.Rel(base, target)
				if err != nil || !filepath.IsLocal(rel) {
					continue
				}
			}
			if err := repairHookFile(path, agent, bin); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", path, err))
			}
		}
	}
	return errors.Join(failures...)
}

func repairHookFile(path, agent, bin string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Contains(data, []byte(dodoHookCmdMarker)) {
		return nil
	}
	next, err := repairHookData(path, agent, bin, data)
	if err != nil || next == nil {
		return err
	}
	return withHookFileLock(path, false, func() error {
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, data) {
			return errors.New("hook file changed during repair")
		}
		return writeHookFileAtomic(path, next, 0600)
	})
}

func repairHookData(path, agent, bin string, data []byte) ([]byte, error) {
	stale := func(cmd string) bool {
		if !isStandaloneDodoHookCmd(cmd, agent) {
			return false
		}
		old := ExtractShellCommandBinary(cmd)
		if old == bin {
			return false
		}
		return (old == "dodo" || filepath.IsAbs(old)) && !isBinaryResolvable(old, nil)
	}
	if agent == "pi" || agent == "opencode" {
		content := string(data)
		cmd := extractManagedJSCommand(agent, content)
		if agent == "pi" && strings.Contains(content, "process.env.DODO_CLI") && ExtractShellCommandBinary(cmd) == "dodo" {
			return nil, nil // Resolved at runtime inside the pane.
		}
		if !isManagedJSHookContent(agent, content) || !stale(cmd) {
			return nil, nil
		}
		declaration := func(binary string) string {
			value, _ := json.Marshal(binary)
			return "const DODO_BIN = " + string(value) + ";"
		}
		old := declaration(ExtractShellCommandBinary(cmd))
		if !strings.Contains(content, old) {
			return nil, errors.New("unrecognized DODO_BIN declaration")
		}
		content = strings.Replace(content, old, declaration(bin), 1)
		content = strings.Replace(content, "// dodo-hook-command: "+cmd, "// dodo-hook-command: "+replaceShellCommandBinary(cmd, bin), 1)
		return []byte(content), nil
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		return nil, err
	}
	key := "hooks"
	if agent == "agy" {
		key = "dodo"
	}
	if _, ok := root[key].(map[string]any); !ok {
		return nil, nil
	}
	// StripJSONC preserves offsets. Splice only the command strings into
	// the original bytes so startup never rewrites comments or other keys.
	src := StripJSONC(data)
	_, _, events, err := locateJSONCObject(src, []string{key})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	last := 0
	var repairList func(jsoncMember, bool) error
	repairList = func(list jsoncMember, nested bool) error {
		if list.valKind != '[' {
			return nil
		}
		for i := skipJSONCTrivia(src, list.valStart+1); i < list.valEnd-1; {
			end, kind, err := scanJSONCValue(src, i)
			if err != nil {
				return err
			}
			if kind == '{' {
				_, fields, err := parseJSONCObject(src, i)
				if err != nil {
					return err
				}
				for _, field := range fields {
					if field.key == "hooks" && !nested {
						if err := repairList(field, true); err != nil {
							return err
						}
					}
					if field.key != "command" || field.valKind != '"' {
						continue
					}
					var cmd string
					if err := json.Unmarshal(src[field.valStart:field.valEnd], &cmd); err != nil {
						return err
					}
					if stale(cmd) {
						value, _ := json.Marshal(replaceShellCommandBinary(cmd, bin))
						out.Write(data[last:field.valStart])
						out.Write(value)
						last = field.valEnd
					}
				}
			}
			i = skipJSONCTrivia(src, end)
			if src[i] == ',' {
				i = skipJSONCTrivia(src, i+1)
			}
		}
		return nil
	}
	for _, event := range events {
		if err := repairList(event, false); err != nil {
			return nil, err
		}
	}
	if last == 0 {
		return nil, nil
	}
	out.Write(data[last:])
	return out.Bytes(), nil
}
