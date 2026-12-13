// placeholders.go 实现 ${NAME} 与 ${NAME:-default} 占位符扫描、缺失检测、展开（全空省略整键）与待脱敏秘密值收集。
package store

import (
	"maps"
	"regexp"
	"sort"
	"strings"
)

const minSecretChars = 6

var (
	placeholderRe      = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)
	exactPlaceholderRe = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*(?::-[^}]*)?\}$`)
	cliSecretFlagRe    = regexp.MustCompile(`^--?([A-Za-z0-9_-]+)(?:=(.*))?$`)
)

// Placeholder 描述配置中声明的一个环境变量占位符；同一变量在任意一处无默认值即视为必填。
type Placeholder struct {
	Name     string
	Optional bool
}

// IsPlaceholder 判断整段值是否恰好为一个占位符表达式（不算作已填写实际值）。
func IsPlaceholder(value string) bool {
	return exactPlaceholderRe.MatchString(strings.TrimSpace(value))
}

// HasPlaceholder 判断值中是否包含任意占位符表达式。
func HasPlaceholder(value string) bool {
	return placeholderRe.MatchString(value)
}

// PlaceholdersOf 扫描单台服务器配置中全部 ${NAME} / ${NAME:-default} 占位符并按首次出现保序返回。
func PlaceholdersOf(server ServerConfig) []Placeholder {
	var texts []string
	if server.Transport == TransportStdio {
		texts = append(texts, server.Command)
		texts = append(texts, server.Args...)
		texts = append(texts, sortedMapValues(server.Env)...)
	} else {
		texts = append(texts, server.URL)
		texts = append(texts, sortedMapValues(server.Headers)...)
	}

	order := make([]string, 0)
	optionalMap := make(map[string]bool)
	for _, text := range texts {
		matches := placeholderRe.FindAllStringSubmatchIndex(text, -1)
		for _, loc := range matches {
			name := text[loc[2]:loc[3]]
			hasDefault := loc[4] >= 0
			if _, exists := optionalMap[name]; !exists {
				order = append(order, name)
				optionalMap[name] = hasDefault
			} else {
				optionalMap[name] = optionalMap[name] && hasDefault
			}
		}
	}
	out := make([]Placeholder, 0, len(order))
	for _, name := range order {
		out = append(out, Placeholder{Name: name, Optional: optionalMap[name]})
	}
	return out
}

func valueForPlaceholder(server ServerConfig, name string, env map[string]string) (string, bool) {
	if own, ok := server.Env[name]; ok && own != "" && !HasPlaceholder(own) {
		return own, true
	}
	if inherited, ok := env[name]; ok && inherited != "" {
		return inherited, true
	}
	return "", false
}

// MissingFor 返回当前环境下尚未填写值的必填占位符名称列表。
func MissingFor(server ServerConfig, env map[string]string) []string {
	var missing []string
	for _, p := range PlaceholdersOf(server) {
		if p.Optional {
			continue
		}
		if _, ok := valueForPlaceholder(server, p.Name, env); !ok {
			missing = append(missing, p.Name)
		}
	}
	return missing
}

// ResolveServer 展开配置中全部 ${NAME} / ${NAME:-default} 占位符并返回可直接用于启动连接的配置副本：
// 1. 取值优先级：服务器自有非占位符 env[NAME] > 登录 shell env[NAME] > 占位符默认值；
// 2. 当某个环境变量或请求头值内含占位符且全部占位符均展开为空串时，整条键被省略；
// 3. 远程 HTTP/SSE 服务展开完成后移除仅用于占位符取值的 Env 字段。
func ResolveServer(server ServerConfig, env map[string]string) ServerConfig {
	out := server.Clone()

	expandText := func(text string) string {
		return expandPlaceholders(text, server, env)
	}
	expandEntries := func(vars map[string]string) map[string]string {
		if len(vars) == 0 {
			return nil
		}
		res := make(map[string]string, len(vars))
		for k, v := range vars {
			locs := placeholderRe.FindAllStringSubmatchIndex(v, -1)
			if len(locs) > 0 {
				allEmpty := true
				for _, loc := range locs {
					if expandSingleMatch(v, loc, server, env) != "" {
						allEmpty = false
						break
					}
				}
				if allEmpty {
					continue
				}
			}
			res[k] = expandText(v)
		}
		if len(res) == 0 {
			return nil
		}
		return res
	}

	if out.Transport == TransportStdio {
		out.Command = expandText(out.Command)
		if len(out.Args) > 0 {
			args := make([]string, len(out.Args))
			for i, a := range out.Args {
				args[i] = expandText(a)
			}
			out.Args = args
		}
		out.Env = expandEntries(out.Env)
		return out
	}

	out.URL = expandText(out.URL)
	out.Headers = expandEntries(out.Headers)
	out.Env = nil
	return out
}

// SecretValues 收集当前配置展开后需要从 stderr 日志中遮蔽的秘密明文（≥6 字符，按长度降序排重）。
func SecretValues(server ServerConfig, env map[string]string) []string {
	found := make(map[string]bool)
	for _, p := range PlaceholdersOf(server) {
		if val, ok := valueForPlaceholder(server, p.Name, env); ok && len(val) >= minSecretChars {
			found[val] = true
		}
	}
	if server.Transport == TransportStdio {
		for k, v := range server.Env {
			if LooksSecret(k) && !HasPlaceholder(v) && len(v) >= minSecretChars {
				found[v] = true
			}
		}
		for i, arg := range server.Args {
			m := cliSecretFlagRe.FindStringSubmatch(arg)
			if len(m) < 2 || !LooksSecret(m[1]) {
				continue
			}
			val := ""
			if strings.Contains(arg, "=") && len(m) >= 3 {
				val = m[2]
			} else if i+1 < len(server.Args) {
				val = server.Args[i+1]
			}
			if val != "" && !HasPlaceholder(val) && len(val) >= minSecretChars {
				found[val] = true
			}
		}
	} else {
		for k, v := range server.Headers {
			if LooksSecret(k) && !HasPlaceholder(v) && len(v) >= minSecretChars {
				found[v] = true
				// 若头值形如 "Bearer <token>" 或 "Basic <cred>"，同时提取凭据主体防止单独泄露。
				if parts := strings.Fields(v); len(parts) == 2 && len(parts[1]) >= minSecretChars {
					found[parts[1]] = true
				}
			}
		}
	}
	out := make([]string, 0, len(found))
	for v := range found {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// EnvSliceToMap 将 os.Environ / sandbox.CommandEnv 返回的 KEY=VAL 切片转为映射。
func EnvSliceToMap(slice []string) map[string]string {
	out := make(map[string]string, len(slice))
	for _, item := range slice {
		if idx := strings.IndexByte(item, '='); idx > 0 {
			out[item[:idx]] = item[idx+1:]
		}
	}
	return out
}

func expandPlaceholders(text string, server ServerConfig, env map[string]string) string {
	locs := placeholderRe.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		b.WriteString(text[last:loc[0]])
		b.WriteString(expandSingleMatch(text, loc, server, env))
		last = loc[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func expandSingleMatch(text string, loc []int, server ServerConfig, env map[string]string) string {
	name := text[loc[2]:loc[3]]
	if val, ok := valueForPlaceholder(server, name, env); ok {
		return val
	}
	if loc[4] >= 0 && loc[5] >= 0 {
		return text[loc[4]:loc[5]]
	}
	return ""
}

func sortedMapValues(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}

// SlotsView 生成插件连接器声明占位符的安全视图列表。
func SlotsView(server ServerConfig) []VarView {
	phs := server.Variables
	if len(phs) == 0 {
		phs = PlaceholdersOf(server)
	}
	out := make([]VarView, 0, len(phs))
	for _, p := range phs {
		val := server.Env[p.Name]
		if HasPlaceholder(val) {
			val = ""
		}
		out = append(out, BuildVarView(p.Name, val, p.Optional))
	}
	return out
}

// WithValues 将用户填写的占位符值写入服务器 Env（空串表示清除该键）。
func WithValues(server ServerConfig, values map[string]string) ServerConfig {
	out := server.Clone()
	env := maps.Clone(out.Env)
	if env == nil {
		env = make(map[string]string)
	}
	for k, v := range values {
		if v == "" {
			delete(env, k)
		} else {
			env[k] = v
		}
	}
	if len(env) == 0 {
		out.Env = nil
	} else {
		out.Env = env
	}
	return out
}
