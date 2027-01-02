package i18n

// `station new moon` (atlana US-2): the same flags as `moons new <name>`.
func init() {
	add(map[string]string{
		"%w: use `station new moon <name> --provider … --purpose … --task …`": "%w: use `station new moon <nome> --provider … --purpose … --task …`",
		"claude, grok, opencode, openai, gemini, openrouter or local":         "claude, grok, opencode, openai, gemini, openrouter ou local",
		"subscription or api_key":                      "subscription ou api_key",
		"the server URL, only for --provider local":    "a URL do servidor, só para --provider local",
		"the model; empty uses the provider's default": "o modelo; vazio usa o padrão do provedor",
		"one line: what this moon is for":              "uma linha: para que serve este moon",
		"a task; repeat for more":                      "uma tarefa; repita para mais",
		"a channel from moons.yaml; repeat for more":   "um canal do moons.yaml; repita para mais",
		"max tokens per session; 0 means no limit":     "máximo de tokens por sessão; 0 é sem limite",
		"the context window; 0 uses 100000":            "a janela de contexto; 0 usa 100000",
		"replace an existing moon.yaml":                "substituir um moon.yaml existente",
		"the folder the moon folder goes in":           "a pasta onde a pasta do moon é criada",
		"the name uses 2-41 lowercase letters, digits and dashes, starting with a letter or digit": "o nome usa de 2 a 41 letras minúsculas, dígitos e hífens, começando com letra ou dígito",
		"--provider is required":             "--provider é obrigatório",
		"--purpose is required":              "--purpose é obrigatório",
		"name at least one task with --task": "dê pelo menos uma tarefa com --task",
		"--provider local needs --endpoint, the http(s) URL of an OpenAI-compatible server": "--provider local precisa de --endpoint, a URL http(s) de um servidor compatível com a OpenAI",
		"--endpoint is only for --provider local":                                           "--endpoint é só para --provider local",
		"--auth is subscription or api_key":                                                 "--auth é subscription ou api_key",
		"token counts can't be negative":                                                    "contagens de tokens não podem ser negativas",
		"%s already exists; add --force to replace it":                                      "%s já existe; use --force para substituí-lo",
		"the moon isn't valid, nothing was written: %s":                                     "o moon não é válido, nada foi escrito: %s",
		"wrote %s": "escrito %s",
		"Next: `moons login %s`, then `moons` to talk to it.":     "Próximo passo: `moons login %s`, depois `moons` para conversar com ele.",
		"worker, orchestrator or watcher; empty sets no role":     "worker, orchestrator ou watcher; vazio não define papel",
		"invalid_role: --role is worker, orchestrator or watcher": "invalid_role: --role é worker, orchestrator ou watcher",
	})
}
