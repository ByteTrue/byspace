package main

func questions(multiKey string) []obj {
	return []obj{
		{"header": "Theme", "question": "Which theme?", "options": []obj{{"label": "Light", "description": "Day"}, {"label": "Dark", "description": "Night"}}, multiKey: false},
		{"header": "Colours", "question": "Which colours?", "options": []obj{{"label": "Blue", "description": "Sky"}, {"label": "Red", "description": "Rose"}}, multiKey: true},
	}
}
