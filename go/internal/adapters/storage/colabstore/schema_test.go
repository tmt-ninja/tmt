package colabstore

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestColabSchemaMatchesNativeMigrationHistory(t *testing.T) {
	// SHA-256 of each trimmed MIGRATIONS entry from
	// extensions/tmt-colab/rust/tmt-colab/src/store/schema.rs at
	// 1e9574057bc952de5a39f7993209a4660060f6b6, the pinned reopen peer.
	// Preserve the historical bytes independently of Go's embedded schema.sql.
	native := []string{
		"9490a9e9d411404bc1fe309b438143866784ab5b42af7b4fcf5da70f3674f8ca", // 01
		"85dbf776e13fb9566123142ff4cf92bd39ba61b336d417eb4677a19edc1e8210", // 02
		"a4630d6e302253c6d6653346716163300a79cf69c3325d20dcdc64bfecf940e2", // 03
		"9bac57c65dce04edf553e23a9e03d9bbbb68a6f62820c42429e1b8087f236e2a", // 04
		"393cba596367368db04c472bb942a1b3f476e007c45bd7db9b811210d0ae3156", // 05
		"1d3a96ebef51d84a7637a05a9f099ff8e2492a9f339f1c2bf771c164b765f835", // 06
		"9d8d5ff5c8953b060f41553f7ebf7c3ea00b338363bf01b7180d0e59c3ead9cb", // 07
		"505967ceb78fa2b7c99a8b29a865f76b7b99a70f4e0be91d149061e8f72793ea", // 08
		"bc57a2f220ca6fcad6732df587a03644f5288b21530211e4353ba9fc28c129f4", // 09
		"7a7210fbc0d9a73dd0a035eddf61ea4ef076beb09c91ad685baafa524bec2265", // 10
		"7d8df064b5b78c9895da04d75b5725176735d6681d2d98fd3e541c8c89ef4a11", // 11
		"bbd3dde76ea6450b0764fd1eda6dbc5480d7ed96fc55c672256556ad3b6bc215", // 12
		"911ddfb50c092c461ce9c37886437ebdf861611ccde670b25e534ac4882ea2c2", // 13
		"dc6ba5802aba9785b14595734806970f2d74c0367cd54e8e167b84fe1b9eade8", // 14
		"49c25f1947f9bd336c51f066263868b9ac4ad9e27f79ae82958782a9ae1ec4a2", // 15
		"254a190a8fc8e5e05bf9ca45f79cb7c1dfafc5f5b177aae8117726ea66d2f143", // 16
		"b3550a4549251c4413a18ed7ef68f0e5f1e2eccf449c61158a8a1f49db1411f9", // 17
		"27e0d31adc8db88fc017696fdf32c9c71ff371feacffbb87e0c4dcb341a79fe4", // 18
		"648c646c2e5ae9b01d59ea3b899ac3a2a5eb9b743acfccfbc9f77b4db08c0b6e", // 19
		"adc935154582ec91f1a943f513ec7c37bcdaa403e58b2c61141ec5f60eea3fee", // 20
		"9e6fc76967b00d372f79bf62428a4e4e93771a929fa79f434b1a836cef0fa2d6", // 21
		"17db4fd369edb9244b9f91d9aeed145c3d04ad8ba6e95d06247f07a63527d11a", // 22
		"c8e2557cec17a08a4a5e698120327e2a6a8e0209849a301a6494616cd70fce7e", // 23
		"555d0466ea9543961d69ffedb16782d44c0288576418e302fcd7584cb4957500", // 24
		"cd9bb78c21d7ee6757f9d842c851578bc54ee410212990fcb8d86fad5c50edd1", // 25
		"4ea2b034bae3e01bf631c6cd41b7225b41a87a059b0e73e369a17a0081efe5fa", // 26
		"8ec125165b5c708773956dfb78db9346ac903e26d7683352a1bd6eaf3523709d", // 27
		"ebaf3e5e3c24a679843fca243bb7aa64e0d82d4ff6cfa9e47617e53e2a48bba5", // 28
		"5668902f1294b9f1d54f59732b6b57dde47d9e4d5d46de08f3dccf69b090fedb", // 29
		"92b973bd6e6ddd3cbfd84bff5f7bf3537717a3b851d5b6ce8f3b276a7c003c55", // 30
		"9ec935820eac44d9f875e5cc0c09107be85a02421b992580e62829a4e498189a", // 31, Go only
	}
	steps, err := schemaSteps()
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != len(native) {
		t.Fatalf("native steps = %d, Go steps = %d", len(native), len(steps))
	}
	for i, sql := range steps {
		if digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(sql)))); digest != native[i] {
			t.Errorf("migration %d differs from the native SQL: got %s, want %s", i+1, digest, native[i])
		}
	}
}
