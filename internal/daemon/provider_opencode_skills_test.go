package daemon

import "testing"

func TestOpenCodeSkillReferences(t *testing.T) {
	o := openCodeConnection{v2: true, commands: []result{command("review", "", "", "skill"), command("docs", "", "", "skill")}}
	input := "中文🙂 /review, /review /docs/api\n`x /docs y`\n~~~go\n/docs\n~~~\n/docs"
	got, skills := o.skillContent(input, 2, true)
	if got != "中文🙂 @review, @review /docs/api\n`x /docs y`\n~~~go\n/docs\n~~~\n@docs" || len(skills) != 2 {
		t.Fatal(got, skills)
	}
	first := object(skills[0]["mention"])
	if first["start"] != 7 || first["end"] != 14 || first["text"] != "@review" {
		t.Fatal(skills)
	}
	got, skills = o.skillContent("/review /docs /review", 0, true)
	if got != "Use the review, docs skills." || len(skills) != 2 || skills[0]["mention"] != nil {
		t.Fatal(got, skills)
	}
	got, skills = o.skillContent("/review", 0, false)
	if got != "@review" || len(skills) != 1 {
		t.Fatal(got, skills)
	}
}
