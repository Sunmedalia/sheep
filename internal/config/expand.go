package config

import (
	"os"
	"strings"
)

// ExpandOptions configures unified ${env:VAR} and ${secret:KEY} placeholder expansion.
type ExpandOptions struct {
	Secrets         map[string]string
	BlockedEnvNames []string            // Case-insensitive env names denied (e.g. scrubbed LLM API key envs in workspace MCP)
	AllowBareToken  bool                // Allow legacy bare ${TOKEN} (checks Secrets then env)
	Getenv          func(string) string // Defaults to os.Getenv
}

// ExpandResult holds the expanded string plus security/redaction metadata.
type ExpandResult struct {
	Value           string
	ResolvedSecrets []string // Non-empty expanded secret/blocked values for error & log redaction
	BlockedEnv      []string // Env var names denied by BlockedEnvNames
	MissingKeys     []string // Unresolved ${secret:KEY} or ${env:VAR} references
}

// ExpandTemplate expands ${env:VAR} and ${secret:KEY} (and optional bare ${TOKEN})
// across Provider headers, ACP env vars, and MCP env/headers with consistent
// security denylist checks and secret redaction tracking.
func ExpandTemplate(raw string, opts ExpandOptions) ExpandResult {
	if !strings.Contains(raw, "${") {
		return ExpandResult{Value: raw}
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	blocked := make(map[string]bool, len(opts.BlockedEnvNames))
	for _, name := range opts.BlockedEnvNames {
		if n := strings.ToUpper(strings.TrimSpace(name)); n != "" {
			blocked[n] = true
		}
	}
	isBlockedEnv := func(name string) bool {
		upper := strings.ToUpper(strings.TrimSpace(name))
		if upper == "" {
			return false
		}
		if blocked[upper] {
			return true
		}
		if len(blocked) > 0 && strings.HasPrefix(upper, "DODO_AGENT_SECRET") {
			return true
		}
		return false
	}

	var out strings.Builder
	var res ExpandResult
	for i := 0; i < len(raw); {
		idx := strings.Index(raw[i:], "${")
		if idx < 0 {
			out.WriteString(raw[i:])
			break
		}
		out.WriteString(raw[i : i+idx])
		end := strings.IndexByte(raw[i+idx+2:], '}')
		if end < 0 {
			out.WriteString(raw[i+idx:])
			break
		}
		token := raw[i+idx+2 : i+idx+2+end]
		if key, ok := strings.CutPrefix(token, "secret:"); ok {
			k := strings.TrimSpace(key)
			if v, exists := opts.Secrets[k]; exists && v != "" {
				out.WriteString(v)
				res.ResolvedSecrets = append(res.ResolvedSecrets, v)
			} else {
				res.MissingKeys = append(res.MissingKeys, "secret:"+k)
			}
		} else if key, ok := strings.CutPrefix(token, "env:"); ok {
			k := strings.TrimSpace(key)
			if isBlockedEnv(k) {
				res.BlockedEnv = append(res.BlockedEnv, k)
			} else if v := getenv(k); v != "" {
				out.WriteString(v)
				res.ResolvedSecrets = append(res.ResolvedSecrets, v)
			} else {
				res.MissingKeys = append(res.MissingKeys, "env:"+k)
			}
		} else if opts.AllowBareToken {
			k := strings.TrimSpace(token)
			if v, exists := opts.Secrets[token]; exists && v != "" {
				out.WriteString(v)
				res.ResolvedSecrets = append(res.ResolvedSecrets, v)
			} else if v, exists := opts.Secrets[k]; exists && v != "" {
				out.WriteString(v)
				res.ResolvedSecrets = append(res.ResolvedSecrets, v)
			} else if isBlockedEnv(k) {
				res.BlockedEnv = append(res.BlockedEnv, k)
			} else if v := getenv(k); v != "" {
				out.WriteString(v)
				res.ResolvedSecrets = append(res.ResolvedSecrets, v)
			} else if k != "" {
				res.MissingKeys = append(res.MissingKeys, k)
			}
		} else {
			// Preserve unknown ${...} syntax literally when bare tokens are disabled.
			out.WriteString(raw[i+idx : i+idx+2+end+1])
		}
		i = i + idx + 2 + end + 1
	}
	res.Value = out.String()
	return res
}

// ExpandProviderConfigHeaders returns a shallow copy of cfg whose Headers values
// have ${env:VAR} and ${secret:KEY} placeholders expanded against secrets.
func ExpandProviderConfigHeaders(cfg LLMProviderConfig, secrets map[string]string) LLMProviderConfig {
	if len(cfg.Headers) == 0 {
		return cfg
	}
	expanded := make(map[string]string, len(cfg.Headers))
	for hk, hv := range cfg.Headers {
		expanded[hk] = ExpandTemplate(hv, ExpandOptions{
			Secrets:        secrets,
			AllowBareToken: false,
		}).Value
	}
	cfg.Headers = expanded
	return cfg
}

// ReferencedSecretKeys returns the set of secret keys referenced via ${secret:KEY}
// (or bare ${KEY} if allowBare is true) inside values.
func ReferencedSecretKeys(values map[string]string, secrets map[string]string, allowBare bool) map[string]bool {
	refs := map[string]bool{}
	for _, raw := range values {
		for i := 0; i < len(raw); {
			idx := strings.Index(raw[i:], "${")
			if idx < 0 {
				break
			}
			end := strings.IndexByte(raw[i+idx+2:], '}')
			if end < 0 {
				break
			}
			token := raw[i+idx+2 : i+idx+2+end]
			if key, ok := strings.CutPrefix(token, "secret:"); ok {
				refs[strings.TrimSpace(key)] = true
			} else if allowBare && !strings.HasPrefix(token, "env:") {
				k := strings.TrimSpace(token)
				if _, ok := secrets[token]; ok {
					refs[token] = true
				} else if _, ok := secrets[k]; ok {
					refs[k] = true
				}
			}
			i = i + idx + 2 + end + 1
		}
	}
	return refs
}
