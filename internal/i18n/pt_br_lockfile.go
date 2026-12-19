package i18n

func init() {
	add(map[string]string{
		"%s: unsupported lockfile version %d (expected %d)": "%s: versão de lockfile %d não suportada (esperado %d)",
		"%s is corrupted: %v":                               "%s corrompido: %v",
		"the lockfile is corrupted":                         "o lockfile está corrompido",
		"%s is empty":                                       "%s está vazio",
	})
}
