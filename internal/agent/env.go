package agent

import "strings"

// secretNameParts flag environment variables that look like credentials.
// Matching on the name catches secrets nobody listed (an operator's cloud
// credentials) as well as ours.
var secretNameParts = []string{
	"TOKEN", "SECRET", "PASSWORD", "PASSWD", "API_KEY", "APIKEY", "CREDENTIAL",
	"PRIVATE_KEY", "ACCESS_KEY", "AUTH", "COOKIE", "SESSION",
}

// secretPrefixes are the namespaces of the addon's own configuration and of
// the services a job container could otherwise talk to as someone else.
var secretPrefixes = []string{
	"OAS_", "OPENAI_", "ANTHROPIC_", "AWS_", "AZURE_", "GCP_", "GOOGLE_", "GITHUB_", "GH_", "GITLAB_",
	"GITEA_", "FORGEJO_", "GIT_", "SSH_", "NPM_CONFIG_", "DOCKER_", "KUBE", "OOA_",
}

// ScrubEnv returns environ without anything that could be a credential: the
// prefixes above, any variable whose name looks secret, and any variable
// whose value contains one of secrets. It also pins settings that keep
// tools non-interactive. The result of a command run with this environment
// cannot show the model a key the process itself held.
func ScrubEnv(environ, secrets []string) []string {
	out := make([]string, 0, len(environ)+4)
next:
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		for _, p := range secretPrefixes {
			if strings.HasPrefix(upper, p) {
				continue next
			}
		}
		for _, part := range secretNameParts {
			if strings.Contains(upper, part) {
				continue next
			}
		}
		for _, s := range secrets {
			if s != "" && strings.Contains(value, s) {
				continue next
			}
		}
		switch upper {
		case "PAGER", "TERM", "CI", "RIPGREP_CONFIG_PATH", "BASH_ENV", "ENV":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_TERMINAL_PROMPT=0", "PAGER=cat", "TERM=dumb", "CI=1")
}

// redactSecrets masks secrets in command output.
func redactSecrets(s string, secrets []string) string {
	for _, sec := range secrets {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}
