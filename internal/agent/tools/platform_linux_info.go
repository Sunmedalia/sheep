package tools

import (
	"fmt"
	"strings"
)

type linuxSystemInfoData struct {
	Distro    string
	Kernel    string
	Arch      string
	CPUs      int
	EnvTag    string // e.g. "docker", "container", "wsl", or ""
	Shell     string
	Sandbox   string
	ToolPaths []namedToolPath
}

type namedToolPath struct {
	Name string
	Path string
}

func parseOSReleasePrettyName(data string) string {
	var name, version string
	for _, raw := range strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		v = strings.ReplaceAll(v, `\"`, `"`)
		switch k {
		case "PRETTY_NAME":
			if v != "" {
				return v
			}
		case "NAME":
			name = v
		case "VERSION_ID":
			version = v
		}
	}
	if name != "" && version != "" {
		return name + " " + version
	}
	if name != "" {
		return name
	}
	return "Linux"
}

func detectLinuxEnvTag(hasDockerEnv, hasContainerEnv bool, procVersion string) string {
	lower := strings.ToLower(procVersion)
	isWSL := strings.Contains(lower, "microsoft") || strings.Contains(lower, "wsl")
	switch {
	case hasDockerEnv && isWSL:
		return "docker,wsl"
	case hasDockerEnv:
		return "docker"
	case hasContainerEnv && isWSL:
		return "container,wsl"
	case hasContainerEnv:
		return "container"
	case isWSL:
		return "wsl"
	default:
		return ""
	}
}

func formatLinuxSystemInfo(d linuxSystemInfoData) string {
	distro := strings.TrimSpace(d.Distro)
	if distro == "" {
		distro = "Linux"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s", distro)
	if k := strings.TrimSpace(d.Kernel); k != "" {
		fmt.Fprintf(&b, " | kernel %s", k)
	}
	if d.Arch != "" {
		fmt.Fprintf(&b, " | %s", d.Arch)
	}
	if d.CPUs > 0 {
		fmt.Fprintf(&b, " | %d CPUs", d.CPUs)
	}
	if d.EnvTag != "" {
		fmt.Fprintf(&b, " | env=%s", d.EnvTag)
	}
	b.WriteByte('\n')
	if d.Shell != "" || d.Sandbox != "" {
		var parts []string
		if d.Shell != "" {
			parts = append(parts, "Shell: "+d.Shell)
		}
		if d.Sandbox != "" {
			parts = append(parts, "Sandbox: "+d.Sandbox)
		}
		b.WriteString(strings.Join(parts, " | "))
		b.WriteByte('\n')
	}
	if len(d.ToolPaths) > 0 {
		b.WriteString("Tools: ")
		for i, tp := range d.ToolPaths {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s=%s", tp.Name, tp.Path)
		}
		b.WriteByte('\n')
	}
	b.WriteString("Loaded schemas: ReadMany, FileInfo, Exec")
	return b.String()
}

// FormatExecDisplayCommand formats a direct execve program+args invocation using
// conservative POSIX quoting so risk classification, sensitive-file checks, and
// audit titles see exact literal arguments.
func FormatExecDisplayCommand(program string, args []string) string {
	return formatExecDisplayCommand(program, args)
}

func formatExecDisplayCommand(program string, args []string) string {
	var b strings.Builder
	writePOSIXToken(&b, program)
	for _, a := range args {
		b.WriteByte(' ')
		writePOSIXToken(&b, a)
	}
	return b.String()
}

func writePOSIXToken(b *strings.Builder, s string) {
	if s == "" {
		b.WriteString("''")
		return
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		isWord := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '/' || c == ':' || c == '@' || c == '%' || c == '+' || c == '=' || c == ',' || c == '-'
		if !isWord {
			safe = false
			break
		}
	}
	if safe {
		b.WriteString(s)
		return
	}
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			b.WriteString(`'\''`)
		} else {
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('\'')
}
