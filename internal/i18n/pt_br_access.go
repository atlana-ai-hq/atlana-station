package i18n

// Moon access (atlana-moons US-37).
func init() {
	add(map[string]string{
		"`access: write` is only for a worker, not a %s; use read or ask":         "`access: write` é só para um worker, não para um %s; use read ou ask",
		"a %s may only read: use `access: read` or leave it out":                  "um %s só pode ler: use `access: read` ou deixe de fora",
		"`access: %s` works only through a subscription CLI (%s), not auth %s":    "`access: %s` só funciona pela CLI de uma assinatura (%s), não com auth %s",
		"%s can't do `access: %s`; use a subscription of %s, or leave access out": "%s não faz `access: %s`; use uma assinatura de %s, ou deixe access de fora",
	})
}
