package bodyutil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type requestMembers struct {
	Model  string `json:"model"`
	Stream *bool  `json:"stream"`
}

func (m requestMembers) String() string {
	stream := "none"
	if m.Stream != nil {
		stream = fmt.Sprint(*m.Stream)
	}
	return fmt.Sprintf("model %q stream %s", m.Model, stream)
}

func contextWithBody(body string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	return c
}

// Reading two members must give what decoding the whole body gives, error or
// not, wherever the body is kept.
func TestDecodeJSONRequestMembersAnswersAsDecodingTheBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	useTempRequestBodyCache(t)

	many := make([]string, 300)
	for i := range many {
		many[i] = fmt.Sprintf(`"m%d":%d`, i, i)
	}
	bodies := map[string]string{
		"both members":           `{"model":"gpt-5.4","input":[{"model":"inner","stream":true}],"stream":true}`,
		"behind the input":       `{"input":"` + strings.Repeat("x", 5000) + `","stream":false,"model":"gpt-5.4"}`,
		"spaces":                 " {\n \"model\" : \"gpt-5.4\" ,\t\"stream\" : true }\n",
		"neither":                `{"input":[]}`,
		"empty object":           `{}`,
		"another case":           `{"Model":"gpt-5.4","STREAM":true}`,
		"two cases, last counts": `{"model":"first","MODEL":"second"}`,
		"escaped name":           `{"mode\u006c":"gpt-5.4"}`,
		"null":                   `{"model":null,"stream":null}`,
		"wrong type":             `{"model":7,"stream":true}`,
		"wrong type of stream":   `{"model":"gpt-5.4","stream":"yes"}`,
		"more than an outline":   `{` + strings.Join(many, ",") + `,"model":"last"}`,
		"array":                  `[{"model":"gpt-5.4"}]`,
		"string":                 `"model"`,
		"repeated name":          `{"model":"first","model":"second"}`,
		"not JSON":               `{"model":"gpt-5.4",`,
		"empty":                  ``,
	}
	for name, body := range bodies {
		for _, threshold := range []int64{1, 1 << 20} {
			t.Run(fmt.Sprintf("%s/spilled above %d", name, threshold), func(t *testing.T) {
				SetRequestBodyDiskThreshold(threshold)
				t.Cleanup(func() { SetRequestBodyDiskThreshold(DefaultRequestBodyDiskThreshold) })
				var want, got requestMembers
				wantErr := DecodeJSONRequestBody(contextWithBody(body), 1<<20, &want)
				c := contextWithBody(body)
				gotErr := DecodeJSONRequestMembers(c, 1<<20, &got, "model", "stream")
				if (wantErr == nil) != (gotErr == nil) || got.String() != want.String() {
					t.Fatalf("got %v, %v; decoding the body gives %v, %v", got, gotErr, want, wantErr)
				}
				rest, err := io.ReadAll(c.Request.Body)
				if err != nil || string(rest) != body {
					t.Fatalf("the body reads %.60q afterwards, %v", rest, err)
				}
			})
		}
	}
}

// countingBodyStorage is a body on disk that counts what is read of it.
type countingBodyStorage struct {
	*noBytesBodyStorage
	read int
}

func (s *countingBodyStorage) Read(p []byte) (int, error) {
	n, err := s.noBytesBodyStorage.Read(p)
	s.read += n
	return n, err
}

func TestDecodeJSONRequestMembersReadsOnlyThem(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"input":"` + strings.Repeat("x", 1<<20) + `","model":"gpt-5.4","stream":true}`)
	storage := &countingBodyStorage{noBytesBodyStorage: newNoBytesBodyStorage(body)}
	c := contextWithBody("")
	c.Set(requestBodyCacheKey, storage)
	if err := CheckJSONRequestBody(c, 2<<20); err != nil {
		t.Fatal(err)
	}
	checked := storage.read
	for range 3 {
		var got requestMembers
		if err := DecodeJSONRequestMembers(c, 2<<20, &got, "model", "stream"); err != nil {
			t.Fatal(err)
		}
		if got.String() != `model "gpt-5.4" stream true` {
			t.Fatalf("got %v", got)
		}
	}
	if storage.bytesCalled || storage.read-checked > 200 {
		t.Fatalf("read %d bytes of the body for two members three times", storage.read-checked)
	}
	if rest, err := io.ReadAll(c.Request.Body); err != nil || !bytes.Equal(rest, body) {
		t.Fatalf("the body reads %d bytes afterwards, %v", len(rest), err)
	}
}

func TestDecodeJSONRequestMembersRefusesABodyOverTheLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var got requestMembers
	err := DecodeJSONRequestMembers(contextWithBody(`{"model":"`+strings.Repeat("x", 100)+`"}`), 50, &got, "model")
	if err == nil || !IsTooLarge(err) || errors.Is(err, io.EOF) {
		t.Fatalf("error = %v", err)
	}
}
