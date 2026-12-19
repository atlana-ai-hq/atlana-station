package i18n

func init() {
	add(map[string]string{
		"invalid source %q (use github:owner/repo//path@ref)": "origem inválida %q (use github:owner/repo//caminho@ref)",
		"source %q: the path must stay inside the repo":       "origem %q: o caminho precisa ficar dentro do repo",
		"source %q: invalid ref":                              "origem %q: ref inválida",
		"%s: no access: %s":                                   "%s sem acesso: %s",
		"empty cache directory":                               "diretório de cache vazio",
		"couldn't clone %s (for private repos, log in with `gh auth login` or set up SSH): %s": "não deu para clonar %s (para repos privados, faça login com `gh auth login` ou configure SSH): %s",
		"couldn't update %s: %w":                           "não deu para atualizar %s: %w",
		"%s: the path %q doesn't exist in commit %s":       "%s: o caminho %q não existe no commit %s",
		"couldn't find the repo's default branch":          "não achei a branch padrão do repo",
		"ref %q doesn't exist in the repo":                 "ref %q não existe no repo",
		"%s: found a half-finished clone; cloning again":   "%s: clone pela metade encontrado; clonando de novo",
		"couldn't move the clone of %s into the cache: %v": "não deu para mover o clone de %s para o cache: %v",
	})
}
