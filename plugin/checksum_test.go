package plugin

import (
	"errors"
	"strings"
	"testing"
)

func Test_NewChecksummer(t *testing.T) {
	cases := []struct {
		Name     string
		Input    string
		Expected error
	}{
		{
			Name: "valid checksums",
			Input: `3a61fff3689f27c89bce22893219919c629d2e10b96e7eadd5fef9f0e90bb353  tflint-ruleset-aws_darwin_amd64.zip
482419fdeed00692304e59558b5b0d915d4727868b88a5adbbbb76f5ed1b537a  tflint-ruleset-aws_linux_amd64.zip
db4eed4c0abcfb0b851da5bbfe8d0c71e1c2b6afe4fd627638a462c655045902  tflint-ruleset-aws_windows_amd64.zip
`,
			Expected: nil,
		},
		{
			Name: "No enough fields",
			Input: `3a61fff3689f27c89bce22893219919c629d2e10b96e7eadd5fef9f0e90bb353
482419fdeed00692304e59558b5b0d915d4727868b88a5adbbbb76f5ed1b537a
db4eed4c0abcfb0b851da5bbfe8d0c71e1c2b6afe4fd627638a462c655045902
`,
			Expected: errors.New("record on line 1: wrong number of fields: expected=2, actual=1"),
		},
		{
			Name: "Too many fields",
			Input: `3a61fff3689f27c89bce22893219919c629d2e10b96e7eadd5fef9f0e90bb353  tflint-ruleset-aws_darwin_amd64.zip  valid
482419fdeed00692304e59558b5b0d915d4727868b88a5adbbbb76f5ed1b537a  tflint-ruleset-aws_linux_amd64.zip  valid
db4eed4c0abcfb0b851da5bbfe8d0c71e1c2b6afe4fd627638a462c655045902  tflint-ruleset-aws_windows_amd64.zip  valid
`,
			Expected: errors.New("record on line 1: wrong number of fields: expected=2, actual=3"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			_, err := NewChecksummer(strings.NewReader(tc.Input))

			if err != nil {
				if tc.Expected == nil {
					t.Fatal(err)
				}
				if err.Error() != tc.Expected.Error() {
					t.Errorf("expected=%s, actual=%s", tc.Expected, err)
				}
			} else {
				if tc.Expected != nil {
					t.Errorf("expected=%s, actual=no errors", tc.Expected)
				}
			}
		})
	}
}

func Test_Checksummer_Verify(t *testing.T) {
	cases := []struct {
		Name      string
		Checksums string
		Input     string
		Filename  string
		Error     error
	}{
		{
			Name:      "valid checksums",
			Checksums: "f6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928  text.txt",
			Input:     "foo bar baz\n",
			Filename:  "text.txt",
			Error:     nil,
		},
		{
			Name:      "checksum mismatched",
			Checksums: "f6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928  text.txt",
			Input:     "baz baz foo\n",
			Filename:  "text.txt",
			Error:     errors.New("Failed to match checksums: expected=f6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928, actual=29f7c2ecd78d7d4583604a9b8ac9c75eb5cb7ef9ee792bdd241dea563baad1b1"),
		},
		{
			Name:      "file not found in checksums",
			Checksums: "f6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928  text.txt",
			Input:     "foo bar baz\n",
			Filename:  "text.png",
			Error:     errors.New("Failed to match checksums: expected=, actual=f6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			checksumReader := strings.NewReader(tc.Checksums)
			inputReader := strings.NewReader(tc.Input)

			checksummer, err := NewChecksummer(checksumReader)
			if err != nil {
				t.Fatal(err)
			}

			err = checksummer.Verify(tc.Filename, inputReader)
			if err != nil {
				if tc.Error == nil {
					t.Fatal(err)
				}
				if err.Error() != tc.Error.Error() {
					t.Errorf("expected=%s, actual=%s", tc.Error, err)
				}
			} else {
				if tc.Error != nil {
					t.Errorf("expected=%s, actual=no errors", tc.Error)
				}
			}
		})
	}
}

func Test_Checksummer_sha256sumVariants(t *testing.T) {
	// sha256sum output as produced on Windows (binary mode marker and CRLF),
	// with a leading ./ on one entry, a UTF-8 BOM, and blank lines.
	checksums := "\ufefff6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928 *text.txt\r\n" +
		"\r\n" +
		"f6f24a11d7cbbbc6d9440aca2eba0f6498755ca90adea14c5e233bf4c04bd928  ./other.txt\n" +
		"\n"
	checksummer, err := NewChecksummer(strings.NewReader(checksums))
	if err != nil {
		t.Fatal(err)
	}
	if err := checksummer.Verify("text.txt", strings.NewReader("foo bar baz\n")); err != nil {
		t.Errorf("binary-mode entry: %v", err)
	}
	if err := checksummer.Verify("other.txt", strings.NewReader("foo bar baz\n")); err != nil {
		t.Errorf("./ entry: %v", err)
	}
}
