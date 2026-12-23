package service

import (
	"encoding/json"
	"testing"

	"vantaloom.dev/sdk/go/acp"
)

// The form Antigravity (agy 1.5.25) sends for its ask_question tool.
const agyQuestionSchema = `{"type":"object","properties":{
 "q1":{"type":"string","title":"喜欢红色还是蓝色？","oneOf":[{"const":"1","title":"红色"},{"const":"2","title":"蓝色"}]},
 "q1_other":{"type":"string","title":"Other","description":"Optional free-form answer to: 喜欢红色还是蓝色？"}
}}`

func TestSchemaFormFoldsOtherAndAnswersByConst(t *testing.T) {
	qs, fields, err := questionsFromElicitation(acp.ElicitationCreateParams{Mode: "form", Message: "The agent has a question.", RequestedSchema: json.RawMessage(agyQuestionSchema)})
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) != 1 || qs[0].ID != "q1" || len(qs[0].Options) != 2 || qs[0].Options[1].Label != "蓝色" || !qs[0].AllowCustom || !qs[0].Optional {
		t.Fatalf("questions = %+v", qs)
	}
	got, err := formContent(fields, json.RawMessage(`{"answers":[{"id":"q1","selected":["蓝色"]}]}`))
	if err != nil || string(got) != `{"q1":"2"}` {
		t.Fatalf("picked = %s, %v", got, err)
	}
	got, err = formContent(fields, json.RawMessage(`{"answers":[{"id":"q1","selected":[],"custom":"绿色"}]}`))
	if err != nil || string(got) != `{"q1_other":"绿色"}` {
		t.Fatalf("typed = %s, %v", got, err)
	}
}

func TestSchemaFormKeepsOrderTypesAndRequired(t *testing.T) {
	schema := `{"type":"object","required":["name"],"properties":{
	 "name":{"type":"string","title":"名字"},
	 "sizes":{"type":"array","title":"尺码","items":{"enum":["s","m","l"],"enumNames":["小","中","大"]}},
	 "count":{"type":"integer","title":"数量"},
	 "ok":{"type":"boolean","title":"确定？"}
	}}`
	qs, fields, err := questionsFromElicitation(acp.ElicitationCreateParams{Mode: "form", RequestedSchema: json.RawMessage(schema)})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, q := range qs {
		ids = append(ids, q.ID)
	}
	if len(ids) != 4 || ids[0] != "name" || ids[1] != "sizes" || ids[2] != "count" || ids[3] != "ok" {
		t.Fatalf("order = %v", ids)
	}
	if qs[0].Optional || !qs[1].Optional || !qs[1].MultiSelect || qs[1].Options[2].Label != "大" || len(qs[3].Options) != 2 {
		t.Fatalf("questions = %+v", qs)
	}
	got, err := formContent(fields, json.RawMessage(`{"answers":[{"id":"name","selected":[],"custom":"小明"},{"id":"sizes","selected":["小","大"]},{"id":"count","selected":[],"custom":"3"},{"id":"ok","selected":["是"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(got, &m)
	if m["name"] != "小明" || m["count"] != float64(3) || m["ok"] != true {
		t.Fatalf("content = %s", got)
	}
	if sizes, _ := m["sizes"].([]any); len(sizes) != 2 || sizes[0] != "s" || sizes[1] != "l" {
		t.Fatalf("sizes = %s", got)
	}
	if _, err := formContent(fields, json.RawMessage(`{"answers":[{"id":"count","selected":[],"custom":"三"}]}`)); err == nil {
		t.Fatal("a non-number for an integer field must fail")
	}
}

// The bridges' English filler for several questions does not reach the workbench; a real sentence does.
func TestCountFillerIsNotTheMessage(t *testing.T) {
	two := []askedQuestion{{ID: "q1", Question: "用哪个？"}, {ID: "q2", Question: "放哪里？"}}
	if got := askMessage("2 questions", two); got != "" {
		t.Fatalf("filler kept: %q", got)
	}
	if got := askMessage(" 发布前确认两件事 ", two); got != "发布前确认两件事" {
		t.Fatalf("message = %q", got)
	}
}

func TestVantaloomQuestionsKeepStructuredAnswers(t *testing.T) {
	_, fields, err := questionsFromElicitation(acp.ElicitationCreateParams{Mode: "form", Meta: map[string]any{
		"vantaloom/questions": []map[string]any{{"id": "q1", "question": "Which?", "allowCustom": true}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if fields != nil {
		t.Fatal("Vantaloom's own questions keep the {answers: [...]} reply")
	}
}
