package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type canvasContextView struct {
	Type            string                    `json:"type"`
	AppState        map[string]any            `json:"appState"`
	Files           map[string]map[string]any `json:"files"`
	Elements        []map[string]any          `json:"elements"`
	Slides          []map[string]any          `json:"slides"`
	Bounds          map[string]float64        `json:"bounds"`
	OmittedElements int                       `json:"omittedElements"`
	OmittedByType   map[string]int            `json:"omittedByType"`
	Note            string                    `json:"note"`
}

func decodeCanvasContext(t *testing.T, content any) (canvasContextView, string) {
	t.Helper()
	encoded, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	var view canvasContextView
	decoder := json.NewDecoder(strings.NewReader(string(encoded)))
	decoder.UseNumber()
	if err := decoder.Decode(&view); err != nil {
		t.Fatalf("decode canvas context: %v", err)
	}
	return view, string(encoded)
}

func numberedPoints(count int) []any {
	points := make([]any, count)
	for index := range points {
		points[index] = []any{index, index * 2}
	}
	return points
}

func TestCanvasContextDocumentDropsImagePayloads(t *testing.T) {
	board := map[string]any{
		"type":    "excalidraw",
		"version": 2,
		"source":  "test",
		"appState": map[string]any{
			"viewBackgroundColor": "#ffffff",
			"gridSize":            20,
			"selectedElementIds":  map[string]any{"screen": true},
			"collaborators":       map[string]any{"peer": map[string]any{"username": "Merlin"}},
		},
		"files": map[string]any{
			"screenshot": map[string]any{
				"mimeType": "image/png",
				"dataURL":  "data:image/png;base64," + strings.Repeat("A", 900_000),
				"created":  1700000000,
			},
		},
		"elements": []any{
			map[string]any{
				"id": "image", "type": "image", "x": 10, "y": 20, "width": 400, "height": 300,
				"fileId": "screenshot", "seed": 12345, "version": 9, "versionNonce": 4711,
				"updated": 1700000000, "index": "a1", "status": "saved",
			},
			map[string]any{
				"id": "doodle", "type": "freedraw", "x": 0, "y": 0, "width": 50, "height": 50,
				"points": numberedPoints(4000), "pressures": numberedPoints(4000),
				"seed": 1, "versionNonce": 2, "strokeColor": "#1e1e1e",
			},
			map[string]any{
				"id": "line", "type": "line", "x": 0, "y": 0, "width": 100, "height": 100,
				"points":      []any{[]any{0, 0}, []any{50, 50}, []any{100, 0}},
				"strokeColor": "#1e1e1e", "boundElements": []any{map[string]any{"id": "label", "type": "text"}},
			},
		},
	}
	data, err := json.Marshal(board)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 900_000 {
		t.Fatalf("fixture is unexpectedly small: %d bytes", len(data))
	}

	view, encoded := decodeCanvasContext(t, mustCanvasContext(t, data))
	if len(encoded) > maxCanvasContextBytes {
		t.Fatalf("canvas context is %d bytes, over the %d byte budget", len(encoded), maxCanvasContextBytes)
	}
	for _, forbidden := range []string{"dataURL", "base64", "versionNonce", "selectedElementIds", "collaborators", `"seed"`, `"index"`, `"updated"`} {
		if strings.Contains(encoded, forbidden) {
			t.Errorf("canvas context still contains %q", forbidden)
		}
	}
	if view.OmittedElements != 0 {
		t.Fatalf("small board lost %d elements", view.OmittedElements)
	}
	if len(view.Elements) != 3 {
		t.Fatalf("elements = %d, want 3", len(view.Elements))
	}
	file := view.Files["screenshot"]
	if file["mimeType"] != "image/png" {
		t.Errorf("file type = %v", file["mimeType"])
	}
	if size, err := file["encodedBytes"].(json.Number).Int64(); err != nil || size < 900_000 {
		t.Errorf("file size = %v, want the encoded payload size", file["encodedBytes"])
	}
	if view.AppState["viewBackgroundColor"] != "#ffffff" || view.AppState["gridSize"] == nil || len(view.AppState) != 2 {
		t.Errorf("app state = %#v", view.AppState)
	}
	if _, present := view.Elements[1]["points"]; present {
		t.Error("freedraw points were kept")
	}
	if count, err := view.Elements[1]["pointCount"].(json.Number).Int64(); err != nil || count != 4000 {
		t.Errorf("freedraw pointCount = %v", view.Elements[1]["pointCount"])
	}
	if _, present := view.Elements[1]["pressures"]; present {
		t.Error("freedraw pressures were kept")
	}
	if points, _ := view.Elements[2]["points"].([]any); len(points) != 3 {
		t.Errorf("line points were trimmed: %#v", view.Elements[2]["points"])
	}
	if view.Elements[2]["strokeColor"] != "#1e1e1e" || view.Elements[2]["boundElements"] == nil {
		t.Errorf("line lost style or bindings: %#v", view.Elements[2])
	}
}

func TestCanvasContextDocumentBoundsHugeBoard(t *testing.T) {
	elements := make([]any, 6000)
	for index := range elements {
		elements[index] = map[string]any{
			"id":   "box-" + strings.Repeat("x", 20) + string(rune('a'+index%26)) + strings.Repeat("y", 10),
			"type": "rectangle", "x": index * 3, "y": index * 5, "width": 180, "height": 90,
			"strokeColor": "1e1e1e", "backgroundColor": "#a5d8ff", "fillStyle": "solid",
			"strokeWidth": 2, "strokeStyle": "solid", "roughness": 1, "opacity": 100,
			"seed": 1234567890, "version": 41, "versionNonce": 987654321,
			"updated": 1700000000, "index": "a100V", "text": strings.Repeat("label ", 20),
		}
	}
	board := map[string]any{"type": "excalidraw", "version": 2, "elements": elements}
	data, err := json.Marshal(board)
	if err != nil {
		t.Fatal(err)
	}

	content, omitted := canvasContextDocument(data, false)
	if !omitted {
		t.Fatal("huge board was not reported as partial")
	}
	view, encoded := decodeCanvasContext(t, content)
	if len(encoded) > maxCanvasContextBytes {
		t.Fatalf("canvas context is %d bytes, over the %d byte budget", len(encoded), maxCanvasContextBytes)
	}
	if view.OmittedElements <= 0 || len(view.Elements) == 0 {
		t.Fatalf("kept %d elements and omitted %d", len(view.Elements), view.OmittedElements)
	}
	kept := 0
	for _, count := range view.OmittedByType {
		kept += count
	}
	if kept != view.OmittedElements {
		t.Errorf("omittedByType counts %d elements, omittedElements says %d", kept, view.OmittedElements)
	}
	if view.Note == "" {
		t.Error("partial view has no note")
	}
	if len(mustMarshal(t, view.Elements[0])) > 400 {
		t.Errorf("degraded element is still too detailed: %s", mustMarshal(t, view.Elements[0]))
	}
}

func TestCanvasContextDocumentKeepsUnparsableBoardWithinBudget(t *testing.T) {
	data := strings.Repeat("x", 3*maxCanvasContextBytes)
	content, omitted := canvasContextDocument([]byte(data), false)
	text, ok := content.(string)
	if !ok {
		t.Fatalf("content = %T, want string", content)
	}
	if omitted {
		t.Error("unparsable board was reported as partially omitted")
	}
	if len(text) > maxCanvasContextBytes+len("\n…truncated") {
		t.Fatalf("truncated text is %d bytes", len(text))
	}
	if !strings.HasSuffix(text, "truncated") {
		t.Error("truncated text is missing the marker")
	}
}

func mustCanvasContext(t *testing.T, data []byte) any {
	t.Helper()
	content, _ := canvasContextDocument(data, false)
	return content
}

// mustFlatCanvasContext is the board view a deck turn starts from.
func mustFlatCanvasContext(t *testing.T, data []byte) any {
	t.Helper()
	content, _ := canvasContextDocument(data, true)
	return content
}

func TestCanvasContextDeckViewIsFlat(t *testing.T) {
	elements := make([]any, 200)
	for index := range elements {
		elements[index] = map[string]any{
			"id":   fmt.Sprintf("el-%03d", index),
			"type": "rectangle", "x": 1234.567891234 + float64(index)*300, "y": 987.654321987,
			"width": 240.5, "height": 120.25, "text": "a label",
			"strokeColor": "#1e1e1e", "backgroundColor": "#a5d8ff", "fillStyle": "solid",
			"strokeWidth": 2, "strokeStyle": "solid", "roughness": 1, "opacity": 100,
			"roundness": map[string]any{"type": 3}, "boundElements": []any{},
			"groupIds": []any{}, "containerId": nil, "seed": 123, "versionNonce": 456,
		}
	}
	data := []byte(mustMarshal(t, map[string]any{"type": "excalidraw", "version": 2, "elements": elements}))

	full := mustMarshal(t, mustCanvasContext(t, data))
	flat := mustMarshal(t, mustFlatCanvasContext(t, data))
	if len(flat)*3 > len(full)*2 {
		t.Fatalf("flat deck view is %d bytes, the full view is %d: not enough smaller", len(flat), len(full))
	}
	for _, forbidden := range []string{"strokeColor", "roundness", "groupIds", "containerId", "fillStyle", "opacity"} {
		if strings.Contains(flat, forbidden) {
			t.Errorf("flat deck view still contains %q", forbidden)
		}
	}
	if !strings.Contains(flat, `"x":1235`) || !strings.Contains(flat, `"y":988`) {
		t.Error("flat deck view kept fractional coordinates")
	}
	if !strings.Contains(flat, "a label") {
		t.Error("flat deck view dropped element text")
	}
}

func TestJSONObjectEnd(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{`{"a":1}`, 7, true},
		{`{"a":{"b":2}}rest`, 13, true},
		{`{"name":"}"}`, 12, true},
		{`{"name":"\"}"}`, 14, true},
		{`{"a":`, 0, false},
		{`{"a":"unterminated}`, 0, false},
	}
	for _, test := range cases {
		end, ok := jsonObjectEnd(test.in)
		if ok != test.ok || (ok && end != test.want) {
			t.Errorf("jsonObjectEnd(%q) = %d, %v; want %d, %v", test.in, end, ok, test.want, test.ok)
		}
	}
}

func TestDeckPreviewStreamEmitsSlidesWhileStreaming(t *testing.T) {
	board := map[string]any{
		"type": "excalidraw",
		"elements": []any{
			map[string]any{"id": "a", "type": "rectangle", "x": 0, "y": 0, "width": 100, "height": 100},
			map[string]any{"id": "b", "type": "rectangle", "x": 300, "y": 0, "width": 100, "height": 100},
		},
	}
	var drafts [][]aiSlideSpec
	stream := &deckPreviewStream{
		board: canvasDeckBoard([]byte(mustMarshal(t, board))),
		push:  func(slides []aiSlideSpec) { drafts = append(drafts, slides) },
	}
	arguments := `{"expectedFilename":"board.excalidraw","slides":[{"name":"One","elementIds":["a"]},` +
		`{"name":"Two","elementIds":["b"]},{"name":"Ghost","elementIds":["missing"]}]}`
	// The model streams tool arguments in ragged pieces, not whole objects.
	for index := 0; index < len(arguments); index += 7 {
		end := min(index+7, len(arguments))
		stream.feed(arguments[index:end])
	}
	if len(drafts) < 2 {
		t.Fatalf("pushed %d drafts, want a draft per finished slide", len(drafts))
	}
	last := drafts[len(drafts)-1]
	if len(last) != 2 {
		t.Fatalf("final draft = %#v, want the two slides that resolve", last)
	}
	if last[0].Name != "One" || last[0].Region == nil || last[0].ElementIDs != nil {
		t.Errorf("first draft slide = %#v, want a resolved region", last[0])
	}
	if last[1].Region == nil || last[1].Region.Width <= 0 {
		t.Errorf("second draft slide = %#v, want a resolved region", last[1])
	}
}

func TestDeckSummary(t *testing.T) {
	if got := deckSummary(1); !strings.Contains(got, "Built 1 slide ") {
		t.Errorf("deckSummary(1) = %q", got)
	}
	if got := deckSummary(9); !strings.Contains(got, "Built 9 slides ") {
		t.Errorf("deckSummary(9) = %q", got)
	}
}

func mustMarshal(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestCanvasContextDocumentReportsDeckAndBounds(t *testing.T) {
	board := map[string]any{
		"type": "excalidraw",
		"excalibur": map[string]any{
			"slides": []any{
				map[string]any{"id": "s1", "x": 100, "y": 200, "zoom": 0.5, "name": "Intro"},
				map[string]any{"id": "s2", "x": 900, "y": 200, "zoom": 1},
				map[string]any{"id": "", "x": 0, "y": 0, "zoom": 1},
				map[string]any{"id": "s3", "x": 0, "y": 0, "zoom": 0},
			},
		},
		"elements": []any{
			map[string]any{"id": "a", "type": "rectangle", "x": 100, "y": 200, "width": 400, "height": 300},
			map[string]any{"id": "b", "type": "text", "x": 700, "y": 100, "width": 200, "height": 50, "text": "hi"},
			map[string]any{"id": "gone", "type": "rectangle", "x": 90000, "y": 90000, "width": 10, "height": 10, "isDeleted": true},
		},
	}
	view, _ := decodeCanvasContext(t, mustCanvasContext(t, []byte(mustMarshal(t, board))))
	if len(view.Slides) != 2 {
		t.Fatalf("slides = %#v, want the two valid anchors", view.Slides)
	}
	if view.Slides[0]["id"] != "s1" || view.Slides[0]["name"] != "Intro" {
		t.Errorf("first slide = %#v", view.Slides[0])
	}
	if _, named := view.Slides[1]["name"]; named {
		t.Errorf("untitled slide grew a name: %#v", view.Slides[1])
	}
	if view.Bounds["x"] != 100 || view.Bounds["y"] != 100 || view.Bounds["width"] != 800 || view.Bounds["height"] != 400 {
		t.Errorf("bounds = %#v, want x=100 y=100 width=800 height=400", view.Bounds)
	}
}

func TestAISlideDeckValidation(t *testing.T) {
	board := deckBoard{
		slides: map[string]string{"s1": "Intro", "s2": "Detail"},
		regions: map[string]aiSlideRegion{
			"box":    {X: 100, Y: 100, Width: 400, Height: 300},
			"label":  {X: 150, Y: 200, Width: 100, Height: 40},
			"doodle": {X: 0, Y: 0, Width: 0, Height: 0},
		},
	}
	region := &aiSlideRegion{X: 0, Y: 0, Width: 400, Height: 300}
	deck := func(slides ...aiSlideSpec) aiSlideDeck {
		return aiSlideDeck{ExpectedFilename: "Board.excalidraw", Slides: slides}
	}

	if err := deck(
		aiSlideSpec{Name: "Overview", Region: region},
		aiSlideSpec{Name: "Group", ElementIDs: []string{"box", "label"}},
		aiSlideSpec{ID: "s1"},
		aiSlideSpec{ID: "s2", Name: "Detail (renamed)"},
	).validate(board); err != nil {
		t.Fatalf("valid deck rejected: %v", err)
	}

	cases := map[string]struct {
		deck aiSlideDeck
		want string
	}{
		"missing filename":    {aiSlideDeck{Slides: []aiSlideSpec{{Name: "A", Region: region}}}, "expectedFilename is required"},
		"empty deck":          {deck(), "provide between 1 and"},
		"unknown slide id":    {deck(aiSlideSpec{ID: "nope"}), `no slide with id "nope"`},
		"id and region":       {deck(aiSlideSpec{ID: "s1", Region: region}), "must not send a region"},
		"id and elements":     {deck(aiSlideSpec{ID: "s1", ElementIDs: []string{"box"}}), "must not send a region"},
		"duplicate id":        {deck(aiSlideSpec{ID: "s1"}, aiSlideSpec{ID: "s1"}), "appears twice"},
		"no framing":          {deck(aiSlideSpec{Name: "A"}), "give the slide the elementIds"},
		"elements and region": {deck(aiSlideSpec{Name: "A", Region: region, ElementIDs: []string{"box"}}), "not both"},
		"unknown element":     {deck(aiSlideSpec{Name: "A", ElementIDs: []string{"ghost"}}), `no element with id "ghost"`},
		"untitled":            {deck(aiSlideSpec{Region: region}), "give the slide a short title"},
		"zero width":          {deck(aiSlideSpec{Name: "A", Region: &aiSlideRegion{Width: 0, Height: 10}}), "greater than zero"},
		"absurd coordinate":   {deck(aiSlideSpec{Name: "A", Region: &aiSlideRegion{X: 1e9, Width: 10, Height: 10}}), "plain scene coordinate"},
	}
	for name, test := range cases {
		err := test.deck.validate(board)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want one mentioning %q", name, err, test.want)
		}
	}

	tooMany := make([]aiSlideSpec, maxAISlides+1)
	for index := range tooMany {
		tooMany[index] = aiSlideSpec{Name: "A", Region: region}
	}
	if err := deck(tooMany...).validate(board); err == nil || !strings.Contains(err.Error(), "provide between") {
		t.Errorf("oversized deck error = %v", err)
	}
}

func TestAISlideDeckResolvesElementGroups(t *testing.T) {
	board := deckBoard{
		slides: map[string]string{},
		regions: map[string]aiSlideRegion{
			"box":   {X: 100, Y: 200, Width: 400, Height: 300},
			"label": {X: 700, Y: 100, Width: 200, Height: 50},
			"dot":   {X: 5000, Y: 5000, Width: 0, Height: 0},
		},
	}

	// Two elements far apart frame their union, padded on every side.
	deck := aiSlideDeck{ExpectedFilename: "Board.excalidraw", Slides: []aiSlideSpec{
		{Name: "Group", ElementIDs: []string{"box", "label"}},
	}}
	deck.resolve(board)
	region := deck.Slides[0].Region
	if region == nil || deck.Slides[0].ElementIDs != nil {
		t.Fatalf("slide = %#v, want a resolved region and no element ids", deck.Slides[0])
	}
	// Union of box and label: x 100..900, y 100..500. The short side is widened to
	// the minimum span, so the framed height is the span, not the union height.
	pad := float64(canvasSlidePadding)
	wantWidth := float64(800) + 2*pad
	wantHeight := float64(canvasSlideMinSpan) + 2*pad
	wantX := 500 - wantWidth/2
	wantY := 300 - wantHeight/2
	if region.X != wantX || region.Y != wantY || region.Width != wantWidth || region.Height != wantHeight {
		t.Errorf("region = %#v, want x=%v y=%v width=%v height=%v", *region, wantX, wantY, wantWidth, wantHeight)
	}

	// A zero-sized element still gets a frame wide enough to read.
	dot := aiSlideDeck{ExpectedFilename: "Board.excalidraw", Slides: []aiSlideSpec{
		{Name: "Dot", ElementIDs: []string{"dot"}},
	}}
	dot.resolve(board)
	got := dot.Slides[0].Region
	if got == nil || got.Width < float64(canvasSlideMinSpan) || got.Height < float64(canvasSlideMinSpan) {
		t.Fatalf("dot region = %#v, want at least %v in each direction", got, canvasSlideMinSpan)
	}
	if center := got.X + got.Width/2; center != 5000 {
		t.Errorf("dot region centre = %v, want 5000", center)
	}

	// A kept slide is untouched.
	kept := aiSlideDeck{ExpectedFilename: "Board.excalidraw", Slides: []aiSlideSpec{{ID: "s1", Name: "Intro"}}}
	kept.resolve(deckBoard{slides: map[string]string{"s1": "Intro"}, regions: nil})
	if kept.Slides[0].Region != nil {
		t.Errorf("kept slide grew a region: %#v", kept.Slides[0])
	}
}

func TestParseAISlideDeckRejectsUnknownFields(t *testing.T) {
	if _, err := parseAISlideDeck(`{"expectedFilename":"Board.excalidraw","slides":[{"name":"A","x":1}]}`); err == nil {
		t.Fatal("stray field behind a missing region was accepted")
	}
	deck, err := parseAISlideDeck(`{"expectedFilename":"Board.excalidraw","slides":[{"name":"A","region":{"x":0,"y":0,"width":10,"height":10}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(deck.Slides) != 1 || deck.Slides[0].Region == nil || deck.Slides[0].Region.Width != 10 {
		t.Fatalf("deck = %#v", deck)
	}
}

func TestPresentationIntentOverridesEditIntent(t *testing.T) {
	// The Slides panel sends this exact prompt, and "Generate" also matches the
	// canvas-edit vocabulary; a deck request must not demand an element edit.
	const deckPrompt = "Generate a presentation from this board."
	if !presentationIntent(deckPrompt) {
		t.Fatal("deck prompt was not recognised as a presentation request")
	}
	if !canvasEditIntent(deckPrompt) {
		t.Fatal("deck prompt no longer matches the edit vocabulary; revisit the override")
	}
}

func TestPresentationIntent(t *testing.T) {
	for _, prompt := range []string{"Make me a presentation of this board", "build a slide deck", "create slides for the workshop", "give me a walkthrough"} {
		if !presentationIntent(prompt) {
			t.Errorf("presentationIntent(%q) = false", prompt)
		}
	}
	for _, prompt := range []string{"draw a flowchart", "what does this box say?", "rename the title element"} {
		if presentationIntent(prompt) {
			t.Errorf("presentationIntent(%q) = true", prompt)
		}
	}
}
