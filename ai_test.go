package main

import (
	"encoding/json"
	"strings"
	"testing"
)

type canvasContextView struct {
	Type            string                    `json:"type"`
	AppState        map[string]any            `json:"appState"`
	Files           map[string]map[string]any `json:"files"`
	Elements        []map[string]any          `json:"elements"`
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

	content, omitted := canvasContextDocument(data)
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
	content, omitted := canvasContextDocument([]byte(data))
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
	content, _ := canvasContextDocument(data)
	return content
}

func mustMarshal(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
