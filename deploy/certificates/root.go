package certificates

import _ "embed"

//go:embed russian_trusted_root_ca.crt
var RussianRoot []byte
