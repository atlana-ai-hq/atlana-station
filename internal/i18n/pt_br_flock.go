package i18n

func init() {
	add(map[string]string{
		"another station process (pid %d) is changing %s; waiting...":          "outro processo do station (pid %d) está alterando %s; aguardando...",
		"timed out waiting for the lock on %s (held by pid %d)":                "tempo esgotado aguardando o lock de %s (mantido pelo pid %d)",
		"another station process (pid %d) is changing %s; try again later":     "outro processo do station (pid %d) está alterando %s; tente de novo mais tarde",
		"another station process is changing this scope; try again later":      "outro processo do station está alterando este escopo; tente de novo mais tarde",
		"file locking isn't supported on %s; concurrent runs aren't protected": "%s não suporta lock de arquivos; execuções simultâneas não ficam protegidas",
		"%s isn't a regular file; remove it and run again":                     "%s não é um arquivo comum; remova-o e rode de novo",
	})
}
