package source

import "testing"

func TestZipBookTitle(t *testing.T) {
	const archive = "https://example.org/weather-station-v2.1.zip"
	pkg := SourceFile{Name: "project/package.json", Data: []byte(`{"name":"@org/weather-tools"}`)}
	readme := SourceFile{Name: "project/README.md", Data: []byte("# Weather Station\n")}
	for _, tc := range []struct {
		files []SourceFile
		want  string
	}{
		{nil, "Weather Station v2.1"},
		{[]SourceFile{pkg}, "Weather Tools"},
		{[]SourceFile{pkg, readme}, "Weather Station"},
	} {
		if got := ZipBookTitle(archive, tc.files); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
