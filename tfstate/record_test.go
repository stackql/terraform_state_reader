package tfstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRecordsDoNotMutateState(t *testing.T) {
	st, err := Parse(openFixture(t, "terraform/1.15.8.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	find := func(opts Options) *ResourceRecord {
		for rec, err := range st.Records(opts) {
			if err != nil {
				t.Fatal(err)
			}
			if rec.Kind == KindResource && rec.Resource.Address == "random_password.secret" {
				return rec.Resource
			}
		}
		t.Fatal("random_password.secret not found")
		return nil
	}
	redacted := find(Options{})
	if redacted.Attributes["result"] != RedactedValue {
		t.Errorf("result not redacted: %v", redacted.Attributes["result"])
	}
	full := find(Options{IncludeSensitive: true})
	if v, _ := full.Attributes["result"].(string); v == RedactedValue || v == "" {
		t.Errorf("result should be present with IncludeSensitive: %v", full.Attributes["result"])
	}
	again := find(Options{})
	if again.Attributes["result"] != RedactedValue {
		t.Errorf("second redacted pass leaked: %v", again.Attributes["result"])
	}
	if !reflect.DeepEqual(redacted.SensitivePaths, []string{"bcrypt_hash", "result"}) {
		t.Errorf("sensitive_paths = %v", redacted.SensitivePaths)
	}
	if !reflect.DeepEqual(full.SensitivePaths, redacted.SensitivePaths) {
		t.Error("sensitive_paths should be reported regardless of redaction")
	}
}

func TestRecordJSONRoundTrip(t *testing.T) {
	st, err := Parse(openFixture(t, "edge/kitchen_sink.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	for rec, err := range st.Records(Options{IncludeSensitive: true}) {
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(b, []byte(`{"kind":"`+string(rec.Kind)+`"`)) {
			t.Errorf("kind is not the first field: %s", b)
		}
		var back Record
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatalf("unmarshal %s: %v", b, err)
		}
		b2, err := json.Marshal(back)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b, b2) {
			t.Errorf("round trip differs:\n %s\n %s", b, b2)
		}
		if back.Kind == KindResource && back.Resource.IndexKey != nil {
			if _, ok := back.Resource.IndexKey.(json.Number); ok {
				t.Errorf("index_key decoded as json.Number: %v", back.Resource.IndexKey)
			}
		}
	}
}

func TestRecordMarshalErrors(t *testing.T) {
	if _, err := json.Marshal(Record{Kind: "bogus"}); err == nil {
		t.Error("expected error for unknown kind")
	}
	if _, err := json.Marshal(Record{Kind: KindMeta}); err == nil {
		t.Error("expected error for missing payload")
	}
	var r Record
	if err := json.Unmarshal([]byte(`{"kind":"bogus"}`), &r); err == nil {
		t.Error("expected error for unknown kind on unmarshal")
	}
}

func TestRedactedValueNotHTMLEscaped(t *testing.T) {
	st, err := Parse(openFixture(t, "terraform/1.5.7.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteJSONL(&buf, st, Options{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"<sensitive>"`) {
		t.Error("expected literal <sensitive> in output")
	}
	if strings.Contains(buf.String(), `\u003c`) {
		t.Error("output is HTML escaped")
	}
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		if !json.Valid(line) {
			t.Errorf("invalid JSON line: %s", line)
		}
	}
}

func TestMetaCounts(t *testing.T) {
	st, err := Parse(openFixture(t, "tofu/1.12.5.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	// Meta counts describe the whole state even when filters apply.
	for rec, err := range st.Records(Options{Kinds: []Kind{KindMeta}, TypeGlobs: []string{"nothing_*"}}) {
		if err != nil {
			t.Fatal(err)
		}
		m := rec.Meta
		if m.ResourceCount != 15 || m.InstanceCount != 21 || m.OutputCount != 5 {
			t.Errorf("meta = %+v", m)
		}
		if m.TerraformVersion != "1.12.5" || m.FormatVersion != 4 {
			t.Errorf("meta = %+v", m)
		}
	}
}

func TestStream(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "terraform", "1.5.7.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("emits all", func(t *testing.T) {
		n := 0
		err := Stream(context.Background(), bytes.NewReader(data), Options{}, func(Record) error { n++; return nil })
		if err != nil {
			t.Fatal(err)
		}
		if n != 27 {
			t.Errorf("emitted %d records, want 27", n)
		}
	})
	t.Run("emit error stops", func(t *testing.T) {
		want := errors.New("stop")
		n := 0
		err := Stream(context.Background(), bytes.NewReader(data), Options{}, func(Record) error {
			n++
			if n == 3 {
				return want
			}
			return nil
		})
		if !errors.Is(err, want) || n != 3 {
			t.Errorf("err = %v, n = %d", err, n)
		}
	})
	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := Stream(ctx, bytes.NewReader(data), Options{}, func(Record) error { return nil })
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("cancel mid stream", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		err := Stream(ctx, bytes.NewReader(data), Options{}, func(Record) error {
			n++
			if n == 2 {
				cancel()
			}
			return nil
		})
		if !errors.Is(err, context.Canceled) || n != 2 {
			t.Errorf("err = %v, n = %d", err, n)
		}
	})
	t.Run("parse error", func(t *testing.T) {
		err := Stream(context.Background(), strings.NewReader(`{"version":3}`), Options{}, func(Record) error { return nil })
		if !errors.Is(err, ErrUnsupportedVersion) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("nil emit", func(t *testing.T) {
		if err := Stream(context.Background(), bytes.NewReader(data), Options{}, nil); err == nil {
			t.Error("expected error")
		}
	})
}

func TestRecordsEarlyBreak(t *testing.T) {
	st, err := Parse(openFixture(t, "terraform/1.5.7.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for range st.Records(Options{}) {
		n++
		if n == 5 {
			break
		}
	}
	if n != 5 {
		t.Errorf("n = %d", n)
	}
}

func TestRecordsBadAttributes(t *testing.T) {
	// attributes that is valid JSON but not an object is rejected at parse
	// time so Records never sees it.
	_, err := Parse(strings.NewReader(`{"version":4,"resources":[{"mode":"managed","type":"t","name":"n","provider":"provider.t","instances":[{"attributes":[1]}]}]}`))
	if err == nil || !strings.Contains(err.Error(), "attributes is not a JSON object") {
		t.Errorf("err = %v", err)
	}
}

func TestOutputRecords(t *testing.T) {
	st, err := Parse(openFixture(t, "edge/kitchen_sink.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	outs := map[string]*OutputRecord{}
	for rec, err := range st.Records(Options{Kinds: []Kind{KindOutput}}) {
		if err != nil {
			t.Fatal(err)
		}
		outs[rec.Output.Name] = rec.Output
	}
	if outs["secret"].Value != RedactedValue || !outs["secret"].Sensitive {
		t.Errorf("secret = %+v", outs["secret"])
	}
	if outs["null"].Value != nil {
		t.Errorf("null = %+v", outs["null"])
	}
	if n, ok := outs["number"].Value.(json.Number); !ok || n.String() != "9007199254740993" {
		t.Errorf("number = %#v", outs["number"].Value)
	}
}
