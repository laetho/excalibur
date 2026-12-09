package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	canvasToolName         = "get_canvas_file"
	canvasOperationsTool   = "apply_canvas_operations"
	slidesToolName         = "apply_slides"
	maxCanvasOperations    = 100
	maxCanvasOperationArgs = 2 << 20
	maxAIToolRounds        = 10
	// maxAISlides caps one deck so a presentation request stays a presentation
	// instead of a slide per element.
	maxAISlides       = 60
	maxSlideArguments = 64 << 10
	// canvasSlidePadding is the breathing room around the elements a slide frames,
	// and canvasSlideMinSpan keeps a single label from filling the viewport.
	canvasSlidePadding = 40
	canvasSlideMinSpan = 500
	// maxDiagramOperations caps one diagram so a large request becomes a
	// high-level view instead of a wall of boxes.
	maxDiagramOperations  = 24
	aiResponseIdleTimeout = 5 * time.Minute
	// maxCanvasContextBytes caps the board JSON handed to the model. The board
	// travels with every tool round, and the gateway in front of Dramallama
	// refuses oversized bodies (nginx answers 413), so the inspection payload is
	// fitted to a fixed budget whatever the drawing contains.
	maxCanvasContextBytes = 384 << 10
)

var errAIChatBoardChanged = errors.New("the chat board is no longer open")

type aiStreamKind string

const (
	aiStreamAnswer   aiStreamKind = "answer"
	aiStreamThinking aiStreamKind = "thinking"
	// aiStreamStatus replaces any earlier status instead of appending: the panel
	// shows one loader line describing the current tool step.
	aiStreamStatus aiStreamKind = "status"
)

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAIRequest struct {
	Model              string          `json:"model"`
	Messages           []openAIMessage `json:"messages"`
	Tools              []any           `json:"tools,omitempty"`
	ToolChoice         any             `json:"tool_choice,omitempty"`
	Stream             bool            `json:"stream"`
	ChatTemplateKwargs map[string]bool `json:"chat_template_kwargs,omitempty"`
}

type openAIResponse struct {
	Choices []struct {
		Message openAIMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Role             string `json:"role,omitempty"`
			Content          string `json:"content,omitempty"`
			ReasoningContent string `json:"reasoning_content,omitempty"`
			Reasoning        string `json:"reasoning,omitempty"`
			Thinking         string `json:"thinking,omitempty"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id,omitempty"`
				Type     string `json:"type,omitempty"`
				Function struct {
					Name      string `json:"name,omitempty"`
					Arguments string `json:"arguments,omitempty"`
				} `json:"function,omitempty"`
			} `json:"tool_calls,omitempty"`
		} `json:"delta"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type openAIModelsResponse struct {
	Data []struct {
		ID        string `json:"id"`
		Model     string `json:"model"`
		Reasoning bool   `json:"reasoning"`
		Options   struct {
			ChatTemplateKwargs map[string]bool `json:"chat_template_kwargs"`
		} `json:"options"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

var canvasTool = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        canvasToolName,
		"description": "Read the currently open Excalidraw canvas file. Returns its filename and the .excalidraw JSON: elements, a trimmed app state, and the files map with image ids, mime types, and sizes. Image bytes are omitted and very large boards are summarized. Call this when the user's request depends on the drawing.",
		"parameters": map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		},
	},
}

var canvasElementTypes = []string{
	"rectangle", "diamond", "ellipse", "line", "arrow", "text", "image",
	"freedraw", "frame", "magicframe", "iframe", "embeddable",
}

func numberPairSchema(description string) map[string]any {
	return map[string]any{
		"type": "array", "description": description,
		"items": map[string]any{"type": "number"}, "minItems": 2, "maxItems": 2,
	}
}

func pointBindingSchema() map[string]any {
	return map[string]any{
		"type": []string{"object", "null"},
		"properties": map[string]any{
			"elementId":  map[string]any{"type": "string"},
			"focus":      map[string]any{"type": "number"},
			"gap":        map[string]any{"type": "number"},
			"fixedPoint": numberPairSchema("Optional normalized binding point [x,y]."),
		},
		"required": []string{"elementId", "focus", "gap"}, "additionalProperties": false,
	}
}

// canvasElementProperties documents the public Excalidraw element model used by
// @excalidraw/excalidraw. Keeping this explicit matters: models otherwise tend
// to invent CSS-like fields or encode points as objects/strings.
func canvasElementProperties(includeProtected bool) map[string]any {
	properties := map[string]any{
		"x":               map[string]any{"type": "number", "description": "Absolute horizontal scene coordinate."},
		"y":               map[string]any{"type": "number", "description": "Absolute vertical scene coordinate."},
		"width":           map[string]any{"type": "number", "minimum": 0},
		"height":          map[string]any{"type": "number", "minimum": 0},
		"angle":           map[string]any{"type": "number", "description": "Rotation in radians."},
		"strokeColor":     map[string]any{"type": "string", "description": "CSS color such as #1e1e1e."},
		"backgroundColor": map[string]any{"type": "string", "description": "CSS color or transparent."},
		"fillStyle":       map[string]any{"type": "string", "enum": []string{"hachure", "cross-hatch", "solid", "zigzag"}},
		"strokeWidth":     map[string]any{"type": "number", "minimum": 0},
		"strokeStyle":     map[string]any{"type": "string", "enum": []string{"solid", "dashed", "dotted"}},
		"roughness":       map[string]any{"type": "number", "minimum": 0},
		"opacity":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
		"roundness": map[string]any{
			"type":       []string{"object", "null"},
			"properties": map[string]any{"type": map[string]any{"type": "integer"}, "value": map[string]any{"type": "number"}},
			"required":   []string{"type"}, "additionalProperties": false,
		},
		"groupIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Nested group IDs, deepest first."},
		"frameId":  map[string]any{"type": []string{"string", "null"}, "description": "ID of the containing frame."},
		"boundElements": map[string]any{
			"type": []string{"array", "null"}, "description": "Arrows and text bound to this element.",
			"items": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}, "type": map[string]any{"type": "string", "enum": []string{"arrow", "text"}}}, "required": []string{"id", "type"}, "additionalProperties": false},
		},
		"link":       map[string]any{"type": []string{"string", "null"}},
		"locked":     map[string]any{"type": "boolean"},
		"customData": map[string]any{"type": "object", "description": "JSON-serializable application metadata."},

		// Linear and free-draw elements.
		"points": map[string]any{
			"type": "array", "description": "line/arrow/freedraw points relative to x/y. Close a polygon by repeating its first point.",
			"items": numberPairSchema("A relative [x,y] point."), "minItems": 2,
		},
		"lastCommittedPoint": map[string]any{"oneOf": []any{numberPairSchema("Last committed relative point."), map[string]any{"type": "null"}}},
		"startBinding":       pointBindingSchema(),
		"endBinding":         pointBindingSchema(),
		"startArrowhead":     map[string]any{"type": []string{"string", "null"}, "enum": []any{"arrow", "bar", "dot", "circle", "circle_outline", "triangle", "triangle_outline", "diamond", "diamond_outline", "crowfoot_one", "crowfoot_many", "crowfoot_one_or_many", nil}},
		"endArrowhead":       map[string]any{"type": []string{"string", "null"}, "enum": []any{"arrow", "bar", "dot", "circle", "circle_outline", "triangle", "triangle_outline", "diamond", "diamond_outline", "crowfoot_one", "crowfoot_many", "crowfoot_one_or_many", nil}},
		"elbowed":            map[string]any{"type": "boolean", "description": "Whether an arrow is an elbow arrow."},
		"fixedSegments":      map[string]any{"type": []string{"array", "null"}, "items": map[string]any{"type": "object", "properties": map[string]any{"start": numberPairSchema("Segment start."), "end": numberPairSchema("Segment end."), "index": map[string]any{"type": "integer"}}, "required": []string{"start", "end", "index"}, "additionalProperties": false}},
		"startIsSpecial":     map[string]any{"type": []string{"boolean", "null"}, "description": "Elbow-arrow special start segment marker."},
		"endIsSpecial":       map[string]any{"type": []string{"boolean", "null"}, "description": "Elbow-arrow special end segment marker."},
		"pressures":          map[string]any{"type": "array", "items": map[string]any{"type": "number", "minimum": 0, "maximum": 1}},
		"simulatePressure":   map[string]any{"type": "boolean"},

		// Text elements.
		"text":          map[string]any{"type": "string"},
		"originalText":  map[string]any{"type": "string"},
		"fontSize":      map[string]any{"type": "number", "exclusiveMinimum": 0},
		"fontFamily":    map[string]any{"type": "integer", "description": "Excalidraw font family ID."},
		"textAlign":     map[string]any{"type": "string", "enum": []string{"left", "center", "right"}},
		"verticalAlign": map[string]any{"type": "string", "enum": []string{"top", "middle", "bottom"}},
		"containerId":   map[string]any{"type": []string{"string", "null"}},
		"autoResize":    map[string]any{"type": "boolean"},
		"lineHeight":    map[string]any{"type": "number", "exclusiveMinimum": 0},

		// Images, frames, iframes, and embeddables.
		"fileId": map[string]any{"type": []string{"string", "null"}, "description": "Existing key in the document files map."},
		"status": map[string]any{"type": "string", "enum": []string{"pending", "saved", "error"}},
		"scale":  numberPairSchema("Image axis scale; each value is normally 1 or -1."),
		"crop":   map[string]any{"type": []string{"object", "null"}, "properties": map[string]any{"x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"}, "width": map[string]any{"type": "number"}, "height": map[string]any{"type": "number"}, "naturalWidth": map[string]any{"type": "number"}, "naturalHeight": map[string]any{"type": "number"}}, "required": []string{"x", "y", "width", "height", "naturalWidth", "naturalHeight"}, "additionalProperties": false},
		"name":   map[string]any{"type": []string{"string", "null"}, "description": "Frame or magic-frame name."},
	}
	if includeProtected {
		properties["id"] = map[string]any{"type": "string"}
		properties["type"] = map[string]any{"type": "string", "enum": canvasElementTypes}
	}
	return properties
}

var canvasOperationsToolDefinition = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        canvasOperationsTool,
		"description": "Modify the open Excalidraw scene with complete element CRUD and z-order operations. Call get_canvas_file first. Supports every public Excalidraw element type except transient selection elements, all common style/geometry/group/frame/link fields, and type-specific text, linear, arrow, freedraw, image, frame, iframe, and embeddable fields. Updates are undoable. Coordinates and point pairs must be JSON numbers. Excalidraw has no triangle type: use a closed line such as [[0,100],[50,0],[100,100],[0,100]].",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expectedFilename": map[string]any{"type": "string", "description": "The exact filename returned by get_canvas_file. The edit is rejected if the user has switched canvases."},
				"operations": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxCanvasOperations,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"op":          map[string]any{"type": "string", "enum": []string{"add", "update", "delete", "reorder"}},
							"id":          map[string]any{"type": "string", "description": "Existing element ID for update/delete/reorder; optional preferred ID for add."},
							"position":    map[string]any{"type": "string", "enum": []string{"front", "back", "before", "after"}, "description": "Optional z-order placement for add; required for reorder."},
							"referenceId": map[string]any{"type": "string", "description": "Existing element used by before/after placement."},
							"element": map[string]any{
								"type":                 "object",
								"description":          "Element for add. Use ellipse for circles. For iframe/embeddable set link. Image fileId must already exist in the file returned by get_canvas_file.",
								"properties":           canvasElementProperties(true),
								"required":             []string{"type", "x", "y"},
								"additionalProperties": false,
							},
							"changes": map[string]any{"type": "object", "description": "Element fields to change. id, type, ordering index, version metadata, and deletion state are managed by Excalidraw and cannot be changed.", "properties": canvasElementProperties(false), "additionalProperties": false, "minProperties": 1},
						},
						"required":             []string{"op"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"expectedFilename", "operations"},
			"additionalProperties": false,
		},
	},
}

type canvasOperation struct {
	Op          string         `json:"op"`
	ID          string         `json:"id,omitempty"`
	Position    string         `json:"position,omitempty"`
	ReferenceID string         `json:"referenceId,omitempty"`
	Element     map[string]any `json:"element,omitempty"`
	Changes     map[string]any `json:"changes,omitempty"`
}

type canvasOperationsInput struct {
	ExpectedFilename string            `json:"expectedFilename"`
	Operations       []canvasOperation `json:"operations"`
}

// aiTools is the advertised tool set for one Merlin turn.
func aiTools() []any {
	return []any{canvasTool, canvasOperationsToolDefinition, slidesToolDefinition}
}

// slidesToolDefinition lets Merlin build the board's deck. A new slide is a
// scene-space region; the presenter fits it to the live canvas, so the model
// never has to divide by the viewport size to pick a zoom level.
var slidesToolDefinition = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        slidesToolName,
		"description": "Replace the open board's slide deck, which the Slides presenter walks through. Call get_canvas_file first: its slides array is the current deck and its bounds is the whole board. A new slide names the elements it shows (elementIds) or frames a scene-space region, and an existing slide is kept by id (optionally renamed). The array becomes the complete deck, in presentation order.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expectedFilename": map[string]any{"type": "string", "description": "The exact filename returned by get_canvas_file. The deck is rejected if the user has switched canvases."},
				"slides": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxAISlides,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":   map[string]any{"type": "string", "description": "An existing slide id from get_canvas_file. Keeps that slide's framing; use it to reorder or rename slides you already have."},
							"name": map[string]any{"type": "string", "description": "Short slide title shown in the presenter. Required for a new slide."},
							"elementIds": map[string]any{
								"type":        "array",
								"minItems":    1,
								"maxItems":    maxCanvasOperations,
								"items":       map[string]any{"type": "string"},
								"description": "Ids of the elements that make up this slide. The presenter frames their combined bounding box, so grouping the shapes and labels of one idea is enough and no coordinates are needed. This is the normal way to frame a new slide.",
							},
							"region": map[string]any{
								"type":        "object",
								"description": "Scene-space rectangle the slide should show. Use it for the whole-board overview from `bounds`, or for an empty area; otherwise frame the slide with elementIds.",
								"properties": map[string]any{
									"x":      map[string]any{"type": "number", "description": "Left edge in absolute scene coordinates."},
									"y":      map[string]any{"type": "number", "description": "Top edge in absolute scene coordinates."},
									"width":  map[string]any{"type": "number", "description": "Region width in scene units."},
									"height": map[string]any{"type": "number", "description": "Region height in scene units."},
								},
								"required":             []string{"x", "y", "width", "height"},
								"additionalProperties": false,
							},
						},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"expectedFilename", "slides"},
			"additionalProperties": false,
		},
	},
}

// aiSlideRegion is a scene-space rectangle a slide should frame.
type aiSlideRegion struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// aiSlideSpec is one deck entry: a new slide framed by elements or by a region,
// or an existing slide kept by id.
type aiSlideSpec struct {
	ID         string         `json:"id,omitempty"`
	Name       string         `json:"name,omitempty"`
	ElementIDs []string       `json:"elementIds,omitempty"`
	Region     *aiSlideRegion `json:"region,omitempty"`
}

// deckBoard is what a deck is checked against: the board's stored slides and the
// scene rectangle of every element, so a slide can name elements instead of
// coordinates.
type deckBoard struct {
	slides  map[string]string
	regions map[string]aiSlideRegion
}

type aiSlideDeck struct {
	ExpectedFilename string        `json:"expectedFilename"`
	Slides           []aiSlideSpec `json:"slides"`
}

func chatCompletionsURL(base string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("enter a valid HTTP or HTTPS Dramallama URL")
	}
	path := strings.TrimRight(parsed.Path, "/")
	switch {
	case strings.HasSuffix(path, "/chat/completions"):
		// The user supplied the complete endpoint.
	case strings.HasSuffix(path, "/v1"):
		path += "/chat/completions"
	default:
		path += "/v1/chat/completions"
	}
	parsed.Path = path
	return parsed.String(), nil
}

// aiModelsURL deliberately uses the gateway's fixed discovery route rather
// than deriving it from the chat-completions path.
func aiModelsURL(base string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("enter a valid HTTP or HTTPS Dramallama URL")
	}
	parsed.Path = "/gate/v1/models"
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func (a *App) effectiveAIKey(replacement string, clear bool) (string, error) {
	if clear {
		return "", nil
	}
	if replacement != "" {
		return replacement, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.store == nil {
		return "", errors.New("store is not ready")
	}
	return a.store.prefs.AI.APIKey, nil
}

// DiscoverAIModels returns the model IDs advertised by Dramallama's gateway.
// A newly entered key takes precedence; otherwise the saved key is used.
func (a *App) DiscoverAIModels(baseURL, apiKey string, clearAPIKey bool) ([]AIModel, error) {
	endpoint, err := aiModelsURL(baseURL)
	if err != nil {
		return nil, err
	}
	key, err := a.effectiveAIKey(apiKey, clearAPIKey)
	if err != nil {
		return nil, err
	}
	return requestAIModels(&http.Client{Timeout: 15 * time.Second}, endpoint, key)
}

func (a *App) SetAISettings(update AISettingsUpdate) error {
	update.BaseURL = strings.TrimSpace(update.BaseURL)
	update.Model = strings.TrimSpace(update.Model)
	if update.Enabled {
		if _, err := chatCompletionsURL(update.BaseURL); err != nil {
			return err
		}
		if update.Model == "" {
			return errors.New("choose a model")
		}
		models, err := a.DiscoverAIModels(update.BaseURL, update.APIKey, update.ClearAPIKey)
		if err != nil {
			return fmt.Errorf("could not validate the model: %w", err)
		}
		if !modelAvailable(models, update.Model) {
			return fmt.Errorf("model %q is not available from Dramallama", update.Model)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.store == nil {
		return errors.New("store is not ready")
	}
	config := &a.store.prefs.AI
	config.Enabled, config.BaseURL, config.Model = update.Enabled, update.BaseURL, update.Model
	if update.ClearAPIKey {
		config.APIKey = ""
	} else if update.APIKey != "" {
		config.APIKey = update.APIKey
	}
	if err := a.store.savePrefs(); err != nil {
		return err
	}
	a.emitSnapshotLocked()
	return nil
}

func modelAvailable(models []AIModel, selected string) bool {
	for _, model := range models {
		if model.Model == selected {
			return true
		}
	}
	return false
}

func requestAIModels(client *http.Client, endpoint, apiKey string) ([]AIModel, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("model discovery failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var result openAIModelsResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("Dramallama returned invalid model JSON (HTTP %d)", response.StatusCode)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := strings.TrimSpace(string(body))
		if result.Error != nil && result.Error.Message != "" {
			message = result.Error.Message
		}
		if len(message) > 500 {
			message = message[:500]
		}
		return nil, fmt.Errorf("Dramallama returned HTTP %d: %s", response.StatusCode, message)
	}
	seen := make(map[string]struct{}, len(result.Data))
	models := make([]AIModel, 0, len(result.Data))
	for _, item := range result.Data {
		item.ID = strings.TrimSpace(item.ID)
		model := strings.TrimSpace(item.Model)
		if model == "" {
			continue
		}
		if _, exists := seen[model]; exists {
			continue
		}
		seen[model] = struct{}{}
		if item.ID == "" {
			item.ID = model
		}
		thinking := item.Reasoning
		if enabled, advertised := item.Options.ChatTemplateKwargs["enable_thinking"]; advertised {
			thinking = enabled
		}
		models = append(models, AIModel{ID: item.ID, Model: model, Thinking: thinking})
	}
	if len(models) == 0 {
		return nil, errors.New("Dramallama returned no models")
	}
	sort.Slice(models, func(i, j int) bool {
		return strings.ToLower(models[i].ID) < strings.ToLower(models[j].ID)
	})
	return models, nil
}

// merlinSystemPrompt is the harness prompt. It keeps the model scoped to the
// open board, encodes the Excalidraw element rules the tool schema cannot
// express, and caps the length of the reply: the panel shows a short summary,
// never blueprints or tool narration.
const merlinSystemPrompt = `You are the AI assistant inside Excalibur. This conversation belongs only to the currently edited board %q (file %q). The current board is provided through get_canvas_file at the start of every user turn; ground your answer in that board and do not carry assumptions from another board. The tool returns a compacted view: embedded images are listed by id, mime type, and size without their bytes, and a board too large for one payload arrives reduced or partial with a note saying what was left out. When that note is present, say which parts of the board you could not see instead of guessing at them.

You can modify the drawing with apply_canvas_operations, which exposes the full persisted Excalidraw element model plus z-ordering. Always inspect first, preserve unrelated elements, use existing IDs for updates/deletes/reordering, and prefer a small number of precise operations. x/y are absolute scene coordinates; line, arrow, and freedraw points are numeric [x,y] pairs relative to the element's x/y. Use ellipse for circles. Excalidraw has no triangle type, so use a closed line. Use frameId to place elements in frames, groupIds for groups, containerId/boundElements for bound text, and startBinding/endBinding for connected arrows. Image fileId values must already exist in the inspected document's files map, which lists ids, mime types, and sizes but never image bytes. Use reorder instead of trying to edit Excalidraw's managed index field. After an edit succeeds, normally report the result instead of repeatedly reading and editing. When a tool reports an error, correct the arguments and retry. Never claim to have inspected or changed the canvas unless the corresponding tool succeeded.

Diagrams: when the user asks for a diagram, pick the fitting form - flowchart for processes, relationship map for dependencies, mind map for concept hierarchies, architecture map for system design, swimlane for cross-actor processes, and class, ER, or sequence diagrams built from boxes, labels, and arrows. Budgets are hard limits on the whole diagram, labels and arrows included: at most 8 shapes in one diagram (6 boxes for class, ER, architecture, and relationship diagrams, 4 lifelines for a sequence diagram, 3-10 steps for a flowchart, 4-6 branches for a mind map). The canvas tool rejects a diagram larger than that, so count before you send. When the request needs more than the budget - for example fifteen classes - draw the most important subset and list the rest as text in your reply; do not ask a follow-up question first. Lay boxes out on a grid with 200-300 unit horizontal and 100-150 unit vertical gaps (columns = ceil(sqrt(count))), or radially around the central topic for mind maps. Use strokeColor #1e1e1e with fills #a5d8ff for primary, #b2f2bb for secondary, #ffd43b for the focus element, and #ffc9c9 for warnings. Bind label text to its container and use fontFamily 5 with fontSize 20. Place new diagrams clear of existing content so the current drawing stays intact.

Presentations: the board can carry a slide deck that the Slides presenter walks through. get_canvas_file reports it as slides (ids, titles, camera anchors), frames (each frame's id, name, and element ids, when the board is organized into frames), plus bounds, the rectangle that holds the whole board; apply_slides replaces the deck.

Deck procedure, which you follow every time a turn asks for a presentation (including when the request comes from the Slides panel's Generate with Merlin button):
1. Call get_canvas_file once. In a deck turn the board arrives flat - id, type, text, geometry, frameId, and frame name - so group by what the text says, where the elements sit, and which frame each element belongs to.
2. Group the elements into the ideas the audience should see, in reading order (top to bottom, left to right), one idea per slide, and give every slide a short title. The board is often organized into frames: treat each frame as one slide, title it with the frame's name, and frame the slide with that frame's element ids (the frames list gives them); for nested frames use the outermost frame. Group loose elements by proximity and text. If there are far more frames than a good deck needs, merge related frames or split a large frame into a few slides, and skip empty frames. Reuse the deck you already have: when a slide in the slides array already covers an idea or frame, keep it by id (preserving its framing) instead of creating a new one.
3. Call apply_slides once with the whole deck. Frame each new slide with the ids of the elements that carry its idea (elementIds); the presenter fits their bounding box, so you never need coordinates. Use region only for the opening overview (bounds) or for an empty area of the board.
4. The panel reports the deck itself, so no closing description is needed; if you write one anyway, keep it to two sentences with no coordinates, no ids, and no slide-by-slide script.
Aim for 6-12 slides, and never more than 60. When the board already has a deck, reuse it: match each existing slide to the idea or frame it covers and keep it by id (preserving its framing), so a slide you already mapped is not rebuilt; add new slides only for ideas not yet covered. Do not edit elements, do not call apply_slides twice with the same deck, and do not ask a clarifying question: pick the deck you would present.

Style: the chat is a narrow side panel, so never send prose walls.
- After a canvas edit: a short summary only - at most three bullets or two sentences saying what changed and anything the user must decide.
- When the user asks a question about the board: a compact structured answer. Optionally open with a short bold heading, then short bullets grouped under a heading or two, with one fitting emoji per heading or bullet for scanning. Keep it to about six bullets.
In both cases: never print JSON, element properties, coordinates, IDs, or a blueprint, never narrate the tool sequence, never repeat the request, and never open with filler such as "Sure" or "I have updated the canvas".`

// AIChat runs a small OpenAI-compatible tool loop. Merlin can inspect the
// current canvas and make bounded, granular, undoable element changes.
func (a *App) AIChat(history []AIChatMessage, model, requestID, boardID string, enableThinking bool) (string, error) {
	a.mu.Lock()
	if a.store == nil {
		a.mu.Unlock()
		return "", errors.New("store is not ready")
	}
	config := a.store.prefs.AI
	board := a.store.board(strings.TrimSpace(boardID))
	if board == nil || a.store.selection != board.ID {
		a.mu.Unlock()
		return "", errAIChatBoardChanged
	}
	boardID = board.ID
	boardName := board.Name
	a.mu.Unlock()
	if !config.Enabled {
		return "", errors.New("Dramallama is disabled in Settings")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = config.Model
	}
	if model == "" {
		return "", errors.New("choose a model")
	}
	config.Model = model
	config.EnableThinking = enableThinking
	endpoint, err := chatCompletionsURL(config.BaseURL)
	if err != nil {
		return "", err
	}
	if len(history) == 0 || len(history) > 100 {
		return "", errors.New("invalid chat history")
	}

	messages := []openAIMessage{{
		Role:    "system",
		Content: fmt.Sprintf(merlinSystemPrompt, boardName, boardID),
	}}
	for _, message := range history {
		if (message.Role != "user" && message.Role != "assistant") || strings.TrimSpace(message.Content) == "" {
			return "", errors.New("invalid chat message")
		}
		messages = append(messages, openAIMessage{Role: message.Role, Content: message.Content})
	}

	client := newAIHTTPClient()
	editRequested := false
	diagramRequested := false
	presentationRequested := false
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].Role == "user" {
			presentationRequested = presentationIntent(history[index].Content)
			// "Generate a presentation" reads as an edit to canvasEditIntent, but the
			// deck is the deliverable: forcing an element edit first would fail the
			// turn for a request that never asked for one.
			editRequested = canvasEditIntent(history[index].Content) && !presentationRequested
			diagramRequested = diagramIntent(history[index].Content)
			break
		}
	}
	// A deck turn only reads and writes slides. It gets the flat board view and a
	// two-tool schema, and it answers from the harness instead of spending a third
	// request asking the model to describe the deck it just built.
	deckTurn := presentationRequested && !editRequested
	tools := aiTools()
	if deckTurn {
		tools = []any{canvasTool, slidesToolDefinition}
	}
	canvasInspected := false
	canvasEdited := false
	canvasOmitted := false
	slidesApplied := false
	slidesBuilt := 0
	var boardData []byte
	emitDelta := func(kind aiStreamKind, delta string) {
		if delta != "" && requestID != "" {
			a.emit("ai:stream", map[string]string{"requestId": requestID, "kind": string(kind), "delta": delta})
		}
	}
	// emitStatus drives the single loader line in the panel. Statuses are
	// replacements, not fragments, so the panel never accumulates tool noise.
	emitStatus := func(text string) {
		if requestID != "" {
			a.emit("ai:stream", map[string]string{"requestId": requestID, "kind": string(aiStreamStatus), "delta": text})
		}
	}
	for turn := 0; turn < maxAIToolRounds; turn++ {
		var toolChoice any
		// Announce the phase before the request: generating an operations payload
		// takes a while, and the loader should not keep claiming it is still
		// reading while the model is drawing.
		if !canvasInspected {
			toolChoice = forceToolChoice(canvasToolName)
			emitStatus("Reading the board")
		} else if editRequested && !canvasEdited {
			toolChoice = forceToolChoice(canvasOperationsTool)
			emitStatus("Drawing")
		} else if presentationRequested && !slidesApplied {
			toolChoice = forceToolChoice(slidesToolName)
			emitStatus("Building the deck")
		}
		answerIsSafe := canvasInspected && (!editRequested || canvasEdited) && (!presentationRequested || slidesApplied)
		onDelta := func(kind aiStreamKind, delta string) {
			// Models may reason while preparing required tool calls. Surface that
			// explicitly, but continue hiding premature prose that could falsely
			// imply a requested canvas edit already succeeded.
			if kind == aiStreamThinking || answerIsSafe {
				emitDelta(kind, delta)
			}
		}
		// A deck turn shows slides while the model is still writing the rest of the
		// deck: the streamed tool arguments are parsed as they arrive and each
		// finished slide is pushed to the panel as a draft.
		var preview *deckPreviewStream
		streamTool := func(name, fragment string) {
			if !deckTurn || (name != "" && name != slidesToolName) {
				return
			}
			if preview == nil {
				preview = newDeckPreviewStream(a, boardID, boardData)
			}
			preview.feed(fragment)
		}
		message, err := requestAIWithToolChoiceStream(client, endpoint, config, messages, tools, toolChoice, onDelta, streamTool)
		if err != nil {
			return "", err
		}
		if len(message.ToolCalls) == 0 {
			content, ok := message.Content.(string)
			if !ok || strings.TrimSpace(content) == "" {
				return "", errors.New("Dramallama returned an empty response")
			}
			if !canvasInspected {
				messages = append(messages, message, openAIMessage{
					Role:    "system",
					Content: "You must inspect the current board with get_canvas_file before answering. Invoke that function now instead of answering from assumptions.",
				})
				continue
			}
			if editRequested && !canvasEdited {
				// Some OpenAI-compatible models ignore tool_choice and print a JSON
				// blueprint as prose. Do not present that as a successful canvas edit.
				reminder := "The user requested an actual canvas edit, but you answered with prose. Invoke the required function tool now. Do not print an element blueprint in the chat."
				if canvasOmitted {
					reminder += " The board was too large to inspect in full, so if the missing elements matter, tell the user which part of the board you could not see instead of guessing."
				}
				messages = append(messages, message, openAIMessage{Role: "system", Content: reminder})
				continue
			}
			if presentationRequested && !slidesApplied {
				// The deck is a tool call, not something to describe; a prose
				// description of slides would leave the board unchanged.
				messages = append(messages, message, openAIMessage{
					Role:    "system",
					Content: "You described a presentation instead of building one. Invoke apply_slides now with the deck as the slides array, and do not print slide coordinates in the chat.",
				})
				continue
			}
			return content, nil
		}
		messages = append(messages, message)
		for _, call := range message.ToolCalls {
			result := ""
			omitted := false
			switch call.Function.Name {
			case canvasToolName:
				emitStatus("Reading the board")
				result, boardData, omitted, err = a.canvasFileForAI(boardID, deckTurn)
				if errors.Is(err, errAIChatBoardChanged) {
					return "", err
				}
				if err != nil {
					encoded, _ := json.Marshal(map[string]string{"error": err.Error()})
					result = string(encoded)
				} else {
					canvasInspected = true
					canvasOmitted = omitted
				}
			case canvasOperationsTool:
				if !canvasInspected {
					err = errors.New("inspect the current board with get_canvas_file before editing it")
				} else if budgetErr := diagramBudgetError(call.Function.Arguments); diagramRequested && budgetErr != nil {
					// Refuse an oversized diagram instead of covering the board: the
					// model then redraws a smaller version within the same turn.
					emitStatus("Simplifying the diagram")
					err = budgetErr
				} else {
					emitStatus("Drawing")
					result, err = a.applyCanvasOperationsForAI(boardID, call.Function.Arguments)
					if err != nil && !errors.Is(err, errAIChatBoardChanged) {
						emitStatus("Retrying the edit")
					}
				}
				if errors.Is(err, errAIChatBoardChanged) {
					return "", err
				}
				if err != nil {
					encoded, _ := json.Marshal(map[string]string{"error": err.Error()})
					result = string(encoded)
				} else {
					canvasEdited = true
				}
			case slidesToolName:
				if !canvasInspected {
					err = errors.New("inspect the current board with get_canvas_file before building a slide deck")
				} else {
					emitStatus("Building the deck")
					result, slidesBuilt, err = a.applySlidesForAI(boardID, call.Function.Arguments)
					if err != nil && !errors.Is(err, errAIChatBoardChanged) {
						emitStatus("Retrying the deck")
					}
				}
				if errors.Is(err, errAIChatBoardChanged) {
					return "", err
				}
				if err != nil {
					encoded, _ := json.Marshal(map[string]string{"error": err.Error()})
					result = string(encoded)
				} else {
					slidesApplied = true
				}
			default:
				result = fmt.Sprintf(`{"error":"unsupported tool %q"}`, call.Function.Name)
			}
			messages = append(messages, openAIMessage{Role: "tool", ToolCallID: call.ID, Content: result})
		}
		// The deck is saved and the panel already lists it, so another round would
		// only buy a sentence about work the user can see.
		if deckTurn && slidesApplied {
			return deckSummary(slidesBuilt), nil
		}
	}
	if !canvasInspected {
		return "", errors.New("Dramallama did not inspect the current board; no contextual answer was produced")
	}
	if editRequested && !canvasEdited {
		return "", errors.New("Dramallama did not invoke the required canvas editing tool; no canvas changes were applied")
	}
	if presentationRequested && !slidesApplied {
		return "", errors.New("Dramallama did not invoke the required slide tool; the board's deck is unchanged")
	}

	// Do not fail the whole chat after useful canvas work just because the model
	// kept iterating. Give it one tool-free turn to summarize what it completed.
	emitStatus("Wrapping up")
	messages = append(messages, openAIMessage{
		Role:    "system",
		Content: fmt.Sprintf("The canvas tool budget of %d rounds is exhausted. Do not request more tools. Briefly summarize the work completed so far and any remaining work.", maxAIToolRounds),
	})
	message, err := requestAIWithToolChoiceStream(client, endpoint, config, messages, nil, nil, emitDelta, nil)
	if err != nil {
		return "", err
	}
	content, ok := message.Content.(string)
	if !ok || strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("Dramallama did not finish after %d iterative canvas tool rounds", maxAIToolRounds)
	}
	return content, nil
}

// diagramIntent reports whether the prompt asks for a generated diagram, which
// is when the element budget is enforced.
func diagramIntent(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	for _, phrase := range []string{
		"diagram", "flowchart", "flow chart", "mind map", "mindmap",
		"swimlane", "swim lane", "sequence chart", "class chart",
		"entity relationship", "data flow", "org chart", "architecture",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// presentationIntent reports whether the prompt asks for a slide deck, which is
// when Merlin has to call the slide tool instead of describing slides.
func presentationIntent(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	for _, phrase := range []string{
		"presentation", "slide deck", "deck", "slides", "present ", "walkthrough",
		"walk through", "storyline", "tell the story",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// diagramBudgetError rejects a diagram that grew past maxDiagramOperations so
// the model has to simplify instead of filling the board. The prompt states the
// same budget; this backs it up because a paragraph alone does not stop a model
// asked for fifteen classes from drawing all fifteen.
func diagramBudgetError(arguments string) error {
	var input struct {
		Operations []json.RawMessage `json:"operations"`
	}
	// Malformed arguments are reported by the apply path with a better message.
	if err := json.Unmarshal([]byte(arguments), &input); err != nil {
		return nil
	}
	if len(input.Operations) <= maxDiagramOperations {
		return nil
	}
	return fmt.Errorf("this diagram sends %d element changes but the per-diagram budget is %d; redraw it with at most 8 shapes including their labels and arrows, and tell the user in your reply which parts you left out", len(input.Operations), maxDiagramOperations)
}

func requestAI(client *http.Client, endpoint string, config AIConfig, messages []openAIMessage) (openAIMessage, error) {
	return requestAIWithTools(client, endpoint, config, messages, aiTools())
}

func requestAIWithTools(client *http.Client, endpoint string, config AIConfig, messages []openAIMessage, tools []any) (openAIMessage, error) {
	return requestAIWithToolChoice(client, endpoint, config, messages, tools, nil)
}

func requestAIWithToolChoice(client *http.Client, endpoint string, config AIConfig, messages []openAIMessage, tools []any, toolChoice any) (openAIMessage, error) {
	return requestAIWithToolChoiceStream(client, endpoint, config, messages, tools, toolChoice, nil, nil)
}

func requestAIWithToolChoiceStream(client *http.Client, endpoint string, config AIConfig, messages []openAIMessage, tools []any, toolChoice any, onDelta func(aiStreamKind, string), onTool func(string, string)) (openAIMessage, error) {
	var chatTemplateKwargs map[string]bool
	if config.EnableThinking {
		chatTemplateKwargs = map[string]bool{"enable_thinking": true}
	}
	payload, err := json.Marshal(openAIRequest{
		Model: config.Model, Messages: messages, Tools: tools, ToolChoice: toolChoice, Stream: true,
		ChatTemplateKwargs: chatTemplateKwargs,
	})
	if err != nil {
		return openAIMessage{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return openAIMessage{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+config.APIKey)
	}
	response, err := client.Do(req)
	if err != nil {
		return openAIMessage{}, fmt.Errorf("Dramallama request failed: %w", err)
	}
	response.Body = newSlidingTimeoutBody(response.Body, aiResponseIdleTimeout)
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 && strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		return decodeAIStream(response.Body, onDelta, onTool)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return openAIMessage{}, err
	}
	var result openAIResponse
	decodeErr := json.Unmarshal(body, &result)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := boundedResponseMessage(body)
		if decodeErr == nil && result.Error != nil && result.Error.Message != "" {
			message = result.Error.Message
		}
		if message == "" {
			message = http.StatusText(response.StatusCode)
		}
		if response.StatusCode == http.StatusRequestEntityTooLarge {
			return openAIMessage{}, fmt.Errorf("Dramallama rejected the request body as too large (HTTP 413): the conversation plus the board context exceeded the gateway limit; start a new chat and try a smaller board")
		}
		if response.StatusCode == http.StatusServiceUnavailable {
			return openAIMessage{}, fmt.Errorf("Dramallama has no available client for this request (HTTP 503): %s", message)
		}
		return openAIMessage{}, fmt.Errorf("Dramallama returned HTTP %d: %s", response.StatusCode, message)
	}
	if decodeErr != nil {
		message := boundedResponseMessage(body)
		if message == "" {
			return openAIMessage{}, fmt.Errorf("Dramallama returned invalid JSON (HTTP %d)", response.StatusCode)
		}
		return openAIMessage{}, fmt.Errorf("Dramallama returned invalid JSON (HTTP %d): %s", response.StatusCode, message)
	}
	if len(result.Choices) == 0 {
		return openAIMessage{}, errors.New("Dramallama returned no choices")
	}
	return result.Choices[0].Message, nil
}

func decodeAIStream(reader io.Reader, onDelta func(aiStreamKind, string), onTool func(string, string)) (openAIMessage, error) {
	message := openAIMessage{Role: "assistant"}
	var content strings.Builder
	toolCalls := make(map[int]*openAIToolCall)
	maxToolIndex := -1
	seenEvent := false
	contentModeKnown := false
	contentIsThinking := false
	var pendingContent strings.Builder
	emitContent := func(delta string) {
		if onDelta == nil || delta == "" {
			return
		}
		kind := aiStreamAnswer
		if contentIsThinking {
			kind = aiStreamThinking
		}
		onDelta(kind, delta)
	}

	scanner := bufio.NewScanner(io.LimitReader(reader, 16<<20))
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		seenEvent = true
		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return openAIMessage{}, fmt.Errorf("Dramallama returned an invalid streaming event: %w", err)
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return openAIMessage{}, fmt.Errorf("Dramallama stream failed: %s", chunk.Error.Message)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Role != "" {
				message.Role = choice.Delta.Role
			}
			thinking := choice.Delta.ReasoningContent + choice.Delta.Reasoning + choice.Delta.Thinking
			if onDelta != nil && thinking != "" {
				onDelta(aiStreamThinking, thinking)
			}
			contentDelta := choice.Delta.Content
			content.WriteString(contentDelta)
			if contentDelta != "" {
				if !contentModeKnown {
					pendingContent.WriteString(contentDelta)
					pending := pendingContent.String()
					trimmed := strings.ToLower(strings.TrimLeft(pending, " \t\r\n"))
					// Some thinking-capable chat templates expose their channel as a
					// leading content marker instead of reasoning_content. Keep that
					// stream collapsible even when the inference server has no
					// reasoning parser configured.
					for _, marker := range []string{"thought\n", "analysis\n"} {
						if strings.HasPrefix(trimmed, marker) {
							contentIsThinking = true
							contentModeKnown = true
							break
						}
					}
					if !contentModeKnown && trimmed != "" {
						couldBeMarker := false
						for _, marker := range []string{"thought\n", "analysis\n"} {
							if strings.HasPrefix(marker, trimmed) {
								couldBeMarker = true
								break
							}
						}
						contentModeKnown = !couldBeMarker
					}
					if contentModeKnown {
						emitContent(pending)
						pendingContent.Reset()
					}
				} else {
					emitContent(contentDelta)
				}
			}
			for _, delta := range choice.Delta.ToolCalls {
				call := toolCalls[delta.Index]
				if call == nil {
					call = &openAIToolCall{}
					toolCalls[delta.Index] = call
				}
				if delta.Index > maxToolIndex {
					maxToolIndex = delta.Index
				}
				call.ID += delta.ID
				call.Type += delta.Type
				call.Function.Name += delta.Function.Name
				call.Function.Arguments += delta.Function.Arguments
				if onTool != nil && delta.Function.Arguments != "" {
					onTool(call.Function.Name, delta.Function.Arguments)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return openAIMessage{}, fmt.Errorf("could not read Dramallama stream: %w", err)
	}
	if pendingContent.Len() > 0 {
		contentIsThinking = false
		emitContent(pendingContent.String())
	}
	if !seenEvent {
		return openAIMessage{}, errors.New("Dramallama returned an empty stream")
	}
	if content.Len() > 0 {
		message.Content = content.String()
	}
	if maxToolIndex >= 0 {
		message.ToolCalls = make([]openAIToolCall, 0, len(toolCalls))
		for index := 0; index <= maxToolIndex; index++ {
			if call := toolCalls[index]; call != nil {
				message.ToolCalls = append(message.ToolCalls, *call)
			}
		}
	}
	if message.Content == nil && len(message.ToolCalls) == 0 {
		return openAIMessage{}, errors.New("Dramallama returned an empty streamed response")
	}
	return message, nil
}

var errAIResponseIdleTimeout = errors.New("Dramallama response timed out")

// newAIHTTPClient limits the wait for response headers, then lets an active SSE
// response continue indefinitely. The body wrapper below resets its five-minute
// idle window whenever any response bytes arrive.
func newAIHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = aiResponseIdleTimeout
	return &http.Client{Transport: transport}
}

type slidingTimeoutBody struct {
	body     io.ReadCloser
	timeout  time.Duration
	activity chan struct{}
	done     chan struct{}
	doneOnce sync.Once
	timedOut atomic.Bool
}

func newSlidingTimeoutBody(body io.ReadCloser, timeout time.Duration) io.ReadCloser {
	wrapped := &slidingTimeoutBody{
		body: body, timeout: timeout,
		activity: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go wrapped.watch()
	return wrapped
}

func (body *slidingTimeoutBody) watch() {
	timer := time.NewTimer(body.timeout)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			body.timedOut.Store(true)
			_ = body.body.Close()
			return
		case <-body.activity:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(body.timeout)
		case <-body.done:
			return
		}
	}
}

func (body *slidingTimeoutBody) Read(buffer []byte) (int, error) {
	count, err := body.body.Read(buffer)
	if count > 0 {
		select {
		case body.activity <- struct{}{}:
		default:
		}
	}
	if err != nil && body.timedOut.Load() {
		return count, fmt.Errorf("%w after %s without data", errAIResponseIdleTimeout, body.timeout)
	}
	return count, err
}

func (body *slidingTimeoutBody) Close() error {
	body.doneOnce.Do(func() { close(body.done) })
	return body.body.Close()
}

func forceToolChoice(name string) map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name": name,
		},
	}
}

// canvasEditIntent is deliberately conservative. It only forces the tool
// state machine for direct imperative edit language; ordinary questions keep
// normal automatic tool selection.
func canvasEditIntent(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	for _, prefix := range []string{"how ", "what ", "why ", "when ", "where ", "who ", "can you explain", "tell me how"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	for _, phrase := range []string{
		"add ", "create ", "draw ", "insert ", "update ", "change ", "edit ",
		"modify ", "delete ", "remove ", "move ", "resize ", "recolor ",
		"colour ", "color ", "replace ", "connect ", "arrange ", "build ", "design ", "generate ",
		"put ", "write on ", "make the canvas", "make this canvas", "make a diagram",
		"make a flowchart", "make a board", "make a card",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func boundedResponseMessage(body []byte) string {
	message := strings.TrimSpace(string(body))
	message = strings.Join(strings.Fields(message), " ")
	if len(message) > 500 {
		message = message[:500]
	}
	return message
}

func (a *App) canvasFileForAI(boardID string, flat bool) (string, []byte, bool, error) {
	name, data, err := a.canvasDataForAI(boardID)
	if err != nil {
		return "", nil, false, err
	}
	content, omitted := canvasContextDocument(data, flat)
	encoded, err := json.Marshal(map[string]any{
		"filename": name,
		"mimeType": "application/vnd.excalidraw+json",
		"content":  content,
	})
	return string(encoded), data, omitted, err
}

// canvasContextDocument renders the open board for the model. The board file can
// be tens of megabytes once it holds a few embedded images, and the whole
// request is refused by the gateway long before that, so Excalidraw's image
// payloads and per-element bookkeeping are dropped and the rest is fitted to
// maxCanvasContextBytes. The second result reports whether elements had to be
// left out.
func canvasContextDocument(data []byte, flat bool) (any, bool) {
	var scene map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&scene); err != nil {
		return canvasContextText(string(data)), false
	}
	rawElements, _ := scene["elements"].([]any)
	document := map[string]any{
		"type":     scene["type"],
		"version":  scene["version"],
		"source":   scene["source"],
		"appState": canvasContextAppState(scene["appState"]),
		"files":    canvasContextFiles(scene["files"]),
	}
	// The deck and the board's bounding box are what a presentation is built
	// from, so they travel with the elements.
	if slides := slidesFromScene(scene); len(slides) > 0 {
		document["slides"] = slides
	}
	if bounds := canvasElementBounds(rawElements); bounds != nil {
		document["bounds"] = bounds
	}
	if frames := canvasFramesSummary(rawElements); len(frames) > 0 {
		document["frames"] = frames
	}
	base, err := json.Marshal(document)
	if err != nil {
		return canvasContextText(string(data)), false
	}
	// Prefer the full element model. A board too large for that degrades to
	// identity, geometry, and text, and finally to as many elements as fit. A
	// deck turn starts flat: framing a slide needs element ids and geometry, not
	// styles, bindings, or point lists, and the flat view is several times
	// smaller, which is most of the time a deck takes to build.
	levels := canvasContextLevels()
	if flat {
		levels = levels[len(levels)-1:]
	}
	for index, level := range levels {
		delete(document, "omittedElements")
		delete(document, "omittedByType")
		delete(document, "note")
		budget := maxCanvasContextBytes - len(base) - 1024
		elements, kept := fitCanvasElements(rawElements, level.render, budget)
		document["elements"] = elements
		if kept == len(rawElements) {
			if level.note != "" {
				document["note"] = level.note
			}
			return document, false
		}
		if index == len(levels)-1 {
			// The last level still overflows, so report what is missing instead
			// of sending a board the gateway would reject.
			document["omittedElements"] = len(rawElements) - kept
			document["omittedByType"] = canvasElementCounts(rawElements[kept:])
			document["note"] = "the board is larger than one inspection payload, so this is a partial view: use the listed ids for edits, and say which parts of the board you could not see rather than guessing at them"
		}
	}
	return document, true
}

// canvasContextLevel is one element view plus the note that explains what it
// left out. Levels run from most to least detailed.
type canvasContextLevel struct {
	render func(map[string]any) map[string]any
	note   string
}

// canvasContextOptionalFields are dropped by the second level. They cost the
// most bytes per element and can be recovered from Excalidraw itself.
var canvasContextOptionalFields = []string{
	"originalText", "points", "lastCommittedPoint", "pressures", "simulatePressure",
	"fixedSegments", "boundElements", "groupIds", "roundness", "status", "scale",
	"crop", "autoResize", "lineHeight",
}

func canvasContextLevels() []canvasContextLevel {
	properties := canvasElementProperties(true)
	render := func(dropped []string) func(map[string]any) map[string]any {
		skipped := make(map[string]struct{}, len(dropped))
		for _, key := range dropped {
			skipped[key] = struct{}{}
		}
		return func(element map[string]any) map[string]any {
			compact := make(map[string]any, len(element))
			for key, value := range element {
				// seed, version, versionNonce, updated, and index are Excalidraw's
				// own bookkeeping: the write tool rejects them and they cost more
				// per element than anything the model reads.
				if _, supported := properties[key]; !supported {
					continue
				}
				if _, drop := skipped[key]; drop {
					continue
				}
				compact[key] = value
			}
			if typeName, _ := compact["type"].(string); typeName == "freedraw" {
				// A single doodle carries thousands of sample points that say little
				// beyond its bounding box, which is already included.
				if points, ok := compact["points"].([]any); ok {
					compact["pointCount"] = len(points)
				}
				delete(compact, "points")
				delete(compact, "pressures")
			}
			return compact
		}
	}
	outline := func(element map[string]any) map[string]any {
		compact := make(map[string]any, 11)
		for _, key := range []string{"id", "type", "x", "y", "width", "height", "text", "containerId", "fileId", "frameId", "name"} {
			value, ok := element[key]
			if !ok || value == nil {
				continue
			}
			// Whole scene units: a coordinate with twelve decimals is noise for
			// both the model and the bytes it costs to send.
			if number, isNumber := jsonFloat(value); isNumber {
				compact[key] = math.Round(number)
				continue
			}
			compact[key] = value
		}
		if text, ok := compact["text"].(string); ok {
			compact["text"] = truncateCanvasText(text, 320)
		}
		return compact
	}
	return []canvasContextLevel{
		{render: render(nil)},
		{
			render: render(canvasContextOptionalFields),
			note:   "the board is large, so this view drops freedraw points, group ids, bound-element lists, and arrow path points; every element is still listed with its id, geometry, text, and styling",
		},
		{
			render: outline,
			note:   "the board is very large, so this is a flat view: identity, geometry, text, and frame membership; use the listed ids for edits and say which parts you could not see rather than guessing",
		},
	}
}

// fitCanvasElements renders elements until the byte budget is spent so the
// encoded list cannot outgrow it.
func fitCanvasElements(elements []any, render func(map[string]any) map[string]any, budget int) ([]any, int) {
	kept := make([]any, 0, len(elements))
	for _, raw := range elements {
		element, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		compact := render(element)
		encoded, err := json.Marshal(compact)
		if err != nil || len(encoded)+1 > budget {
			break
		}
		budget -= len(encoded) + 1
		kept = append(kept, compact)
	}
	return kept, len(kept)
}

// canvasElementCounts summarizes the elements a partial view leaves out.
func canvasElementCounts(elements []any) map[string]int {
	counts := make(map[string]int, 8)
	for _, raw := range elements {
		element, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typeName, _ := element["type"].(string)
		if typeName == "" {
			typeName = "unknown"
		}
		counts[typeName]++
	}
	return counts
}

// canvasContextFiles lists embedded images by id without their base64 payloads.
func canvasContextFiles(value any) map[string]any {
	files, ok := value.(map[string]any)
	if !ok || len(files) == 0 {
		return nil
	}
	listed := make(map[string]any, len(files))
	for id, raw := range files {
		entry, _ := raw.(map[string]any)
		compact := make(map[string]any, 2)
		if mimeType, ok := entry["mimeType"]; ok {
			compact["mimeType"] = mimeType
		}
		if data, ok := entry["dataURL"].(string); ok {
			compact["encodedBytes"] = len(data)
		}
		listed[id] = compact
	}
	return listed
}

// canvasContextAppState keeps the few app-state fields that describe the board.
func canvasContextAppState(value any) map[string]any {
	appState, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	trimmed := make(map[string]any, 2)
	for _, key := range []string{"viewBackgroundColor", "gridSize"} {
		if field, ok := appState[key]; ok {
			trimmed[key] = field
		}
	}
	if len(trimmed) == 0 {
		return nil
	}
	return trimmed
}

// canvasFramesSummary lists each frame on the board with its name and the ids
// of the elements it contains, so a deck can be built frame by frame instead of
// the model re-deriving frame membership from per-element frameId.
func canvasFramesSummary(rawElements []any) []map[string]any {
	frames := make([]map[string]any, 0)
	elementIdsByFrame := make(map[string][]string)
	for _, raw := range rawElements {
		element, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := element["id"].(string)
		if id == "" {
			continue
		}
		if typeName, _ := element["type"].(string); typeName == "frame" || typeName == "magicframe" {
			frame := map[string]any{"id": id}
			if name, _ := element["name"].(string); strings.TrimSpace(name) != "" {
				frame["name"] = name
			}
			frames = append(frames, frame)
		}
		if frameId, _ := element["frameId"].(string); frameId != "" {
			elementIdsByFrame[frameId] = append(elementIdsByFrame[frameId], id)
		}
	}
	for _, frame := range frames {
		id, _ := frame["id"].(string)
		if ids, ok := elementIdsByFrame[id]; ok {
			frame["elementIds"] = ids
		}
	}
	return frames
}

// slidesFromScene returns the board's stored slide anchors, trimmed to the
// fields a deck is described by. Anchors are camera centre points plus a zoom,
// which is what the Slides presenter restores.
func slidesFromScene(scene map[string]any) []map[string]any {
	excalibur, _ := scene["excalibur"].(map[string]any)
	stored, _ := excalibur["slides"].([]any)
	slides := make([]map[string]any, 0, len(stored))
	for _, item := range stored {
		slide, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := slide["id"].(string)
		x, hasX := jsonFloat(slide["x"])
		y, hasY := jsonFloat(slide["y"])
		zoom, hasZoom := jsonFloat(slide["zoom"])
		if id == "" || !hasX || !hasY || !hasZoom || zoom <= 0 {
			continue
		}
		anchor := map[string]any{"id": id, "x": roundCanvasNumber(x), "y": roundCanvasNumber(y), "zoom": roundCanvasNumber(zoom)}
		if name, _ := slide["name"].(string); strings.TrimSpace(name) != "" {
			anchor["name"] = name
		}
		slides = append(slides, anchor)
	}
	return slides
}

// canvasDeckBoard reads what a deck is checked and resolved against: the board's
// stored slides and the scene rectangle of every element, so a slide can name the
// elements it shows instead of computing coordinates.
func canvasDeckBoard(data []byte) deckBoard {
	board := deckBoard{slides: make(map[string]string, 8), regions: make(map[string]aiSlideRegion, 64)}
	var scene map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&scene); err != nil {
		return board
	}
	for _, slide := range slidesFromScene(scene) {
		id, _ := slide["id"].(string)
		name, _ := slide["name"].(string)
		board.slides[id] = name
	}
	elements, _ := scene["elements"].([]any)
	for _, raw := range elements {
		element, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if deleted, _ := element["isDeleted"].(bool); deleted {
			continue
		}
		id, _ := element["id"].(string)
		x, hasX := jsonFloat(element["x"])
		y, hasY := jsonFloat(element["y"])
		if id == "" || !hasX || !hasY {
			continue
		}
		width, _ := jsonFloat(element["width"])
		height, _ := jsonFloat(element["height"])
		board.regions[id] = aiSlideRegion{X: x, Y: y, Width: width, Height: height}
	}
	return board
}

// canvasElementBounds is the scene rectangle that holds every element, which is
// what an overview slide frames. Deleted elements are ignored.
func canvasElementBounds(elements []any) map[string]any {
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	count := 0
	for _, raw := range elements {
		element, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if deleted, _ := element["isDeleted"].(bool); deleted {
			continue
		}
		x, hasX := jsonFloat(element["x"])
		y, hasY := jsonFloat(element["y"])
		if !hasX || !hasY {
			continue
		}
		width, _ := jsonFloat(element["width"])
		height, _ := jsonFloat(element["height"])
		minX = math.Min(minX, x)
		minY = math.Min(minY, y)
		maxX = math.Max(maxX, x+width)
		maxY = math.Max(maxY, y+height)
		count++
	}
	if count == 0 {
		return nil
	}
	return map[string]any{
		"x":      roundCanvasNumber(minX),
		"y":      roundCanvasNumber(minY),
		"width":  roundCanvasNumber(maxX - minX),
		"height": roundCanvasNumber(maxY - minY),
	}
}

// jsonFloat reads a scene number regardless of whether the document was decoded
// with json.Number or into plain floats.
func jsonFloat(value any) (float64, bool) {
	var number float64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		number = parsed
	case float64:
		number = typed
	default:
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return number, true
}

// roundCanvasNumber trims scene coordinates to centimetres so a large deck does
// not spend bytes on float noise nobody can see.
func roundCanvasNumber(value float64) float64 {
	return math.Round(value*100) / 100
}

// canvasContextText keeps unparsable board content inside the same budget.
func canvasContextText(data string) string {
	if len(data) <= maxCanvasContextBytes {
		return data
	}
	cut := maxCanvasContextBytes
	for cut > 0 && !utf8.RuneStart(data[cut]) {
		cut--
	}
	return data[:cut] + "\n…truncated"
}

func truncateCanvasText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// canvasDataForAI obtains the freshest webview state. takePending consumes the
// frontend's pending save, so persist it immediately before returning it.
func (a *App) canvasDataForAI(boardID string) (string, []byte, error) {
	boardID = strings.TrimSpace(boardID)
	a.mu.Lock()
	selected := a.store != nil && boardID != "" && a.store.selection == boardID
	a.mu.Unlock()
	if !selected {
		return "", nil, errAIChatBoardChanged
	}
	pending, err := a.takePending()
	if err != nil {
		return "", nil, err
	}
	if pending != nil {
		if pending.Name+fileExtension != boardID {
			return "", nil, errAIChatBoardChanged
		}
		if err := a.CanvasChange(pending.Name, pending.JSON); err != nil {
			return "", nil, err
		}
		return pending.Name + fileExtension, []byte(pending.JSON), nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.store == nil || a.store.selection != boardID {
		return "", nil, errAIChatBoardChanged
	}
	board := a.store.board(boardID)
	if board == nil {
		return "", nil, errors.New("the selected canvas is unavailable")
	}
	data, err := a.store.readBoard(*board)
	return board.ID, data, err
}

// applySlidesForAI validates a deck and hands it to the open board. The webview
// owns the anchors - they live in React state and inside the saved JSON - so the
// backend validates and emits, and the canvas turns regions into camera anchors
// with its live viewport size and saves the deck through its normal path.
func (a *App) applySlidesForAI(boardID, arguments string) (string, int, error) {
	if len(arguments) > maxSlideArguments {
		return "", 0, errors.New("slide deck request is too large")
	}
	name, data, err := a.canvasDataForAI(boardID)
	if err != nil {
		return "", 0, err
	}
	deck, err := parseAISlideDeck(arguments)
	if err != nil {
		return "", 0, err
	}
	if deck.ExpectedFilename != name {
		return "", 0, errors.New("the open canvas changed; call get_canvas_file again before building slides")
	}
	board := canvasDeckBoard(data)
	if err := deck.validate(board); err != nil {
		return "", 0, err
	}
	deck.resolve(board)
	a.emit("canvas:ai-slides", map[string]any{"boardId": boardID, "slides": deck.Slides})
	encoded, err := json.Marshal(map[string]any{
		"ok":     true,
		"slides": len(deck.Slides),
		"note":   "the deck is saved; the Slides panel lists it and Present walks through it",
	})
	return string(encoded), len(deck.Slides), err
}

// deckPreviewStream parses the streamed apply_slides arguments so the panel can
// show slides while the model is still writing the rest of the deck. Model output
// is a growing JSON string, so it keeps the unconsumed tail and emits every slide
// object that has arrived complete.
type deckPreviewStream struct {
	board   deckBoard
	push    func(slides []aiSlideSpec)
	rest    string
	started bool
	slides  []aiSlideSpec
	emitted int
}

func newDeckPreviewStream(app *App, boardID string, data []byte) *deckPreviewStream {
	stream := &deckPreviewStream{board: canvasDeckBoard(data)}
	stream.push = func(slides []aiSlideSpec) {
		app.emit("canvas:ai-slides", map[string]any{"boardId": boardID, "slides": slides, "preview": true})
	}
	return stream
}

func (p *deckPreviewStream) feed(fragment string) {
	if p == nil || fragment == "" {
		return
	}
	p.rest += fragment
	if !p.started {
		key := strings.Index(p.rest, `"slides"`)
		if key < 0 {
			return
		}
		open := strings.IndexByte(p.rest[key:], '[')
		if open < 0 {
			return
		}
		p.rest = p.rest[key+open+1:]
		p.started = true
	}
	for {
		rest := strings.TrimLeft(p.rest, " \t\r\n,")
		if !strings.HasPrefix(rest, "{") {
			p.rest = rest
			return
		}
		end, ok := jsonObjectEnd(rest)
		if !ok {
			p.rest = rest
			return
		}
		var spec aiSlideSpec
		if err := json.Unmarshal([]byte(rest[:end]), &spec); err == nil {
			p.slides = append(p.slides, spec)
			p.emit()
		}
		p.rest = rest[end:]
	}
}

// emit resolves the slides that are valid on their own and pushes the draft deck
// to the panel. A slide that is still half written, or that names elements the
// board does not have, is simply not shown yet.
func (p *deckPreviewStream) emit() {
	draft := make([]aiSlideSpec, 0, len(p.slides))
	for _, slide := range p.slides {
		// The filename check belongs to the finished deck; a preview already holds
		// the board it is framing.
		one := aiSlideDeck{ExpectedFilename: "preview", Slides: []aiSlideSpec{slide}}
		if err := one.validate(p.board); err != nil {
			continue
		}
		one.resolve(p.board)
		draft = append(draft, one.Slides[0])
	}
	if len(draft) == p.emitted {
		return
	}
	p.emitted = len(draft)
	p.push(draft)
}

// jsonObjectEnd reports the index just past the object that starts at the front of
// s. A negative result means the object is still streaming in.
func jsonObjectEnd(s string) (int, bool) {
	depth := 0
	inString := false
	escaped := false
	for index := 0; index < len(s); index++ {
		character := s[index]
		if inString {
			switch {
			case escaped:
				escaped = false
			case character == '\\':
				escaped = true
			case character == '"':
				inString = false
			}
			continue
		}
		switch character {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return index + 1, true
			}
		}
	}
	return 0, false
}

// deckSummary is the chat reply for a deck turn. The harness writes it instead of
// asking the model to describe its own deck, which would cost another round trip
// over the whole board.
func deckSummary(count int) string {
	if count == 1 {
		return "Built 1 slide — press Present to walk through it."
	}
	return fmt.Sprintf("Built %d slides — press Present to walk through them.", count)
}

// parseAISlideDeck decodes the tool arguments strictly: the schema is closed, so
// an unexpected field is a mistake worth reporting instead of ignoring.
func parseAISlideDeck(arguments string) (aiSlideDeck, error) {
	var deck aiSlideDeck
	decoder := json.NewDecoder(strings.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&deck); err != nil {
		return aiSlideDeck{}, fmt.Errorf("invalid slide deck: %w", err)
	}
	return deck, nil
}

// validate checks one deck against the board it targets. A deck is a full
// replacement, so an existing slide has to be kept by id, while a new slide names
// the elements that make it up or the region it frames.
func (deck aiSlideDeck) validate(board deckBoard) error {
	if strings.TrimSpace(deck.ExpectedFilename) == "" {
		return errors.New("expectedFilename is required; pass the filename returned by get_canvas_file")
	}
	if len(deck.Slides) == 0 || len(deck.Slides) > maxAISlides {
		return fmt.Errorf("provide between 1 and %d slides", maxAISlides)
	}
	used := make(map[string]struct{}, len(deck.Slides))
	for index, slide := range deck.Slides {
		slot := index + 1
		title := strings.TrimSpace(slide.Name)
		if utf8.RuneCountInString(title) > 80 {
			return fmt.Errorf("slide %d: keep the title under 80 characters", slot)
		}
		if id := strings.TrimSpace(slide.ID); id != "" {
			if slide.Region != nil || len(slide.ElementIDs) > 0 {
				return fmt.Errorf("slide %d: %q keeps an existing slide, so it must not send a region or elementIds; frame a new slide without an id", slot, id)
			}
			if _, ok := board.slides[id]; !ok {
				return fmt.Errorf("slide %d: no slide with id %q on this board; use an id returned by get_canvas_file, or frame a new slide", slot, id)
			}
			if _, duplicate := used[id]; duplicate {
				return fmt.Errorf("slide %d: slide %q appears twice in the deck", slot, id)
			}
			used[id] = struct{}{}
			continue
		}
		if title == "" {
			return fmt.Errorf("slide %d: give the slide a short title", slot)
		}
		switch {
		case slide.Region != nil && len(slide.ElementIDs) > 0:
			return fmt.Errorf("slide %d: frame the slide with elementIds or with region, not both", slot)
		case slide.Region == nil && len(slide.ElementIDs) == 0:
			return fmt.Errorf("slide %d: give the slide the elementIds it should show, or a region", slot)
		case slide.Region != nil:
			if err := slide.Region.validate(); err != nil {
				return fmt.Errorf("slide %d: %w", slot, err)
			}
		default:
			if len(slide.ElementIDs) > maxCanvasOperations {
				return fmt.Errorf("slide %d: frame at most %d elements per slide", slot, maxCanvasOperations)
			}
			for _, id := range slide.ElementIDs {
				if _, ok := board.regions[strings.TrimSpace(id)]; !ok {
					return fmt.Errorf("slide %d: no element with id %q on this board; use ids returned by get_canvas_file", slot, id)
				}
			}
		}
	}
	return nil
}

// resolve turns a slide's element ids into the region the presenter frames. The
// union is padded so labels and arrowheads are not clipped at the viewport edge.
func (deck *aiSlideDeck) resolve(board deckBoard) {
	for index := range deck.Slides {
		slide := &deck.Slides[index]
		if len(slide.ElementIDs) == 0 {
			continue
		}
		framed := aiSlideRegion{}
		started := false
		for _, id := range slide.ElementIDs {
			rect := board.regions[strings.TrimSpace(id)]
			if !started {
				framed = rect
				started = true
				continue
			}
			framed = unionCanvasRegions(framed, rect)
		}
		padded := padCanvasRegion(framed, canvasSlidePadding)
		slide.Region = &padded
		slide.ElementIDs = nil
	}
}

func unionCanvasRegions(left, right aiSlideRegion) aiSlideRegion {
	minX := math.Min(left.X, right.X)
	minY := math.Min(left.Y, right.Y)
	maxX := math.Max(left.X+left.Width, right.X+right.Width)
	maxY := math.Max(left.Y+left.Height, right.Y+right.Height)
	return aiSlideRegion{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}
}

// padCanvasRegion adds breathing room around a framed group and keeps a lone label
// from being zoomed until it fills the screen.
func padCanvasRegion(region aiSlideRegion, pad float64) aiSlideRegion {
	width := math.Max(region.Width, canvasSlideMinSpan) + 2*pad
	height := math.Max(region.Height, canvasSlideMinSpan) + 2*pad
	centerX := region.X + region.Width/2
	centerY := region.Y + region.Height/2
	return aiSlideRegion{X: centerX - width/2, Y: centerY - height/2, Width: width, Height: height}
}

func (region aiSlideRegion) validate() error {
	for _, field := range []struct {
		name  string
		value float64
	}{{"x", region.X}, {"y", region.Y}, {"width", region.Width}, {"height", region.Height}} {
		if math.IsNaN(field.value) || math.IsInf(field.value, 0) || math.Abs(field.value) > 1e7 {
			return fmt.Errorf("region %s must be a plain scene coordinate", field.name)
		}
	}
	if region.Width <= 0 || region.Height <= 0 {
		return errors.New("region width and height must be greater than zero")
	}
	return nil
}

func (a *App) applyCanvasOperationsForAI(boardID, arguments string) (string, error) {
	if len(arguments) > maxCanvasOperationArgs {
		return "", errors.New("canvas operation request is too large")
	}
	name, data, err := a.canvasDataForAI(boardID)
	if err != nil {
		return "", err
	}
	updated, result, err := applyCanvasOperations(data, []byte(arguments), name)
	if err != nil {
		return "", err
	}
	// The frontend restores/normalizes the elements before applying them and
	// captures the update in Excalidraw's undo stack. Its regular onChange path
	// then persists and broadcasts the scene.
	a.emit("canvas:ai-operations", map[string]any{"boardId": boardID, "json": string(updated)})
	result["filename"] = name
	encoded, err := json.Marshal(result)
	return string(encoded), err
}

func applyCanvasOperations(document, arguments []byte, currentFilename string) ([]byte, map[string]any, error) {
	if !json.Valid(document) {
		return nil, nil, errors.New("the current canvas is not valid JSON")
	}
	var input canvasOperationsInput
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.UseNumber()
	if err := decoder.Decode(&input); err != nil {
		return nil, nil, fmt.Errorf("invalid canvas operations: %w", err)
	}
	if strings.TrimSpace(input.ExpectedFilename) == "" || input.ExpectedFilename != currentFilename {
		return nil, nil, errors.New("the open canvas changed; call get_canvas_file again before editing")
	}
	if len(input.Operations) == 0 || len(input.Operations) > maxCanvasOperations {
		return nil, nil, fmt.Errorf("provide between 1 and %d canvas operations", maxCanvasOperations)
	}
	var scene map[string]any
	documentDecoder := json.NewDecoder(bytes.NewReader(document))
	documentDecoder.UseNumber()
	if err := documentDecoder.Decode(&scene); err != nil {
		return nil, nil, fmt.Errorf("could not read the canvas: %w", err)
	}
	rawElements, ok := scene["elements"].([]any)
	if !ok {
		return nil, nil, errors.New("the canvas has no elements array")
	}
	elements := make([]map[string]any, len(rawElements))
	byID := make(map[string]int, len(rawElements))
	for i, raw := range rawElements {
		element, ok := raw.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("canvas element %d is invalid", i)
		}
		elements[i] = element
		if id, _ := element["id"].(string); id != "" {
			byID[id] = i
		}
	}

	applied := make([]map[string]string, 0, len(input.Operations))
	for index, operation := range input.Operations {
		op := strings.ToLower(strings.TrimSpace(operation.Op))
		id := strings.TrimSpace(operation.ID)
		switch op {
		case "add":
			if operation.Element == nil {
				return nil, nil, fmt.Errorf("operation %d: add requires element", index+1)
			}
			element := operation.Element
			if id == "" {
				id, _ = element["id"].(string)
				id = strings.TrimSpace(id)
			}
			if id == "" {
				id = fmt.Sprintf("ai-%d-%d", time.Now().UnixNano(), index)
			}
			if _, exists := byID[id]; exists {
				return nil, nil, fmt.Errorf("operation %d: element %q already exists", index+1, id)
			}
			if err := validateNewCanvasElement(element); err != nil {
				return nil, nil, fmt.Errorf("operation %d: %w", index+1, err)
			}
			element["id"] = id
			setElementDefaults(element, index)
			elements = append(elements, element)
			if err := placeCanvasElement(&elements, id, operation.Position, operation.ReferenceID); err != nil {
				return nil, nil, fmt.Errorf("operation %d: %w", index+1, err)
			}
			byID = canvasElementPositions(elements)
		case "update":
			position, exists := byID[id]
			if id == "" || !exists {
				return nil, nil, fmt.Errorf("operation %d: element %q was not found", index+1, id)
			}
			if len(operation.Changes) == 0 {
				return nil, nil, fmt.Errorf("operation %d: update requires changes", index+1)
			}
			for key, value := range operation.Changes {
				if forbiddenCanvasChange(key) {
					return nil, nil, fmt.Errorf("operation %d: field %q cannot be changed", index+1, key)
				}
				if _, supported := canvasElementProperties(false)[key]; !supported {
					return nil, nil, fmt.Errorf("operation %d: unsupported element field %q", index+1, key)
				}
				if err := validateCanvasChange(key, value); err != nil {
					return nil, nil, fmt.Errorf("operation %d: %w", index+1, err)
				}
				elements[position][key] = value
			}
			bumpElementVersion(elements[position])
		case "delete":
			position, exists := byID[id]
			if id == "" || !exists {
				return nil, nil, fmt.Errorf("operation %d: element %q was not found", index+1, id)
			}
			elements[position]["isDeleted"] = true
			bumpElementVersion(elements[position])
		case "reorder":
			if id == "" {
				return nil, nil, fmt.Errorf("operation %d: reorder requires id", index+1)
			}
			if _, exists := byID[id]; !exists {
				return nil, nil, fmt.Errorf("operation %d: element %q was not found", index+1, id)
			}
			if strings.TrimSpace(operation.Position) == "" {
				return nil, nil, fmt.Errorf("operation %d: reorder requires position", index+1)
			}
			if err := placeCanvasElement(&elements, id, operation.Position, operation.ReferenceID); err != nil {
				return nil, nil, fmt.Errorf("operation %d: %w", index+1, err)
			}
			byID = canvasElementPositions(elements)
		default:
			return nil, nil, fmt.Errorf("operation %d: unsupported operation %q", index+1, operation.Op)
		}
		applied = append(applied, map[string]string{"op": op, "id": id})
	}

	serialized := make([]any, len(elements))
	for i := range elements {
		serialized[i] = elements[i]
	}
	scene["elements"] = serialized
	updated, err := json.Marshal(scene)
	if err != nil {
		return nil, nil, err
	}
	return updated, map[string]any{"ok": true, "applied": applied}, nil
}

func forbiddenCanvasChange(key string) bool {
	switch key {
	case "id", "type", "index", "version", "versionNonce", "updated", "isDeleted":
		return true
	default:
		return false
	}
}

func validateNewCanvasElement(element map[string]any) error {
	properties := canvasElementProperties(true)
	for key := range element {
		if _, supported := properties[key]; !supported {
			return fmt.Errorf("unsupported element field %q", key)
		}
	}
	typeName, _ := element["type"].(string)
	typeName = strings.TrimSpace(typeName)
	supported := false
	for _, candidate := range canvasElementTypes {
		if typeName == candidate {
			supported = true
			break
		}
	}
	if !supported {
		return fmt.Errorf("unsupported element type %q", typeName)
	}
	if !finiteJSONNumber(element["x"]) || !finiteJSONNumber(element["y"]) {
		return errors.New("add requires finite numeric x/y coordinates")
	}
	for _, field := range []string{"width", "height", "angle", "strokeWidth", "roughness", "opacity", "fontSize", "lineHeight"} {
		if value, exists := element[field]; exists && !finiteJSONNumber(value) {
			return fmt.Errorf("field %q must be a finite JSON number", field)
		}
	}
	if typeName == "text" {
		if text, ok := element["text"].(string); !ok || text == "" {
			return errors.New("text elements require non-empty text")
		}
	}
	if typeName == "line" || typeName == "arrow" || typeName == "freedraw" {
		if points, exists := element["points"]; exists && !validCanvasPoints(points) {
			return errors.New("points must contain at least two finite numeric [x,y] pairs")
		}
	}
	return nil
}

func validCanvasPoints(value any) bool {
	points, ok := value.([]any)
	if !ok || len(points) < 2 {
		return false
	}
	for _, rawPoint := range points {
		point, ok := rawPoint.([]any)
		if !ok || len(point) != 2 || !finiteJSONNumber(point[0]) || !finiteJSONNumber(point[1]) {
			return false
		}
	}
	return true
}

func validateCanvasChange(key string, value any) error {
	switch key {
	case "x", "y", "width", "height", "angle", "strokeWidth", "roughness", "opacity", "fontSize", "lineHeight":
		if !finiteJSONNumber(value) {
			return fmt.Errorf("field %q must be a finite JSON number", key)
		}
	case "points":
		if !validCanvasPoints(value) {
			return errors.New("points must contain at least two finite numeric [x,y] pairs")
		}
	}
	return nil
}

func canvasElementPositions(elements []map[string]any) map[string]int {
	positions := make(map[string]int, len(elements))
	for index, element := range elements {
		if id, _ := element["id"].(string); id != "" {
			positions[id] = index
		}
	}
	return positions
}

// placeCanvasElement changes array order, which is Excalidraw's canonical
// back-to-front z-order. Empty placement leaves a newly added element in front.
func placeCanvasElement(elements *[]map[string]any, id, position, referenceID string) error {
	position = strings.ToLower(strings.TrimSpace(position))
	if position == "" {
		return nil
	}
	items := *elements
	positions := canvasElementPositions(items)
	current, exists := positions[id]
	if !exists {
		return fmt.Errorf("element %q was not found", id)
	}
	if position != "front" && position != "back" && position != "before" && position != "after" {
		return fmt.Errorf("unsupported position %q", position)
	}
	if (position == "before" || position == "after") && strings.TrimSpace(referenceID) == "" {
		return fmt.Errorf("position %q requires referenceId", position)
	}
	if referenceID == id {
		return errors.New("referenceId must identify a different element")
	}

	moved := items[current]
	items = append(items[:current], items[current+1:]...)
	switch position {
	case "front":
		items = append(items, moved)
	case "back":
		items = append([]map[string]any{moved}, items...)
	case "before", "after":
		positions = canvasElementPositions(items)
		reference, found := positions[strings.TrimSpace(referenceID)]
		if !found {
			return fmt.Errorf("reference element %q was not found", referenceID)
		}
		if position == "after" {
			reference++
		}
		items = append(items, nil)
		copy(items[reference+1:], items[reference:])
		items[reference] = moved
	}
	*elements = items
	return nil
}

func finiteJSONNumber(value any) bool {
	var number float64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return false
		}
		number = parsed
	case float64:
		number = typed
	default:
		return false
	}
	return !math.IsNaN(number) && !math.IsInf(number, 0)
}

func setElementDefaults(element map[string]any, offset int) {
	defaults := map[string]any{
		"angle": 0, "strokeColor": "#1e1e1e", "backgroundColor": "transparent",
		"fillStyle": "solid", "strokeWidth": 2, "strokeStyle": "solid", "roughness": 1,
		"opacity": 100, "width": 100, "height": 100, "seed": time.Now().UnixNano() + int64(offset),
		"version": 1, "versionNonce": time.Now().UnixNano() & 0x7fffffff, "isDeleted": false,
		"groupIds": []any{}, "frameId": nil, "roundness": nil, "boundElements": nil,
		"link": nil, "locked": false,
	}
	for key, value := range defaults {
		if _, exists := element[key]; !exists {
			element[key] = value
		}
	}
	typeName, _ := element["type"].(string)
	switch typeName {
	case "line", "arrow":
		if _, exists := element["points"]; !exists {
			element["points"] = []any{[]any{0, 0}, []any{100, 100}}
		}
		for key, value := range map[string]any{"lastCommittedPoint": nil, "startBinding": nil, "endBinding": nil, "startArrowhead": nil} {
			if _, exists := element[key]; !exists {
				element[key] = value
			}
		}
		if _, exists := element["endArrowhead"]; !exists {
			if typeName == "arrow" {
				element["endArrowhead"] = "arrow"
			} else {
				element["endArrowhead"] = nil
			}
		}
		if typeName == "arrow" {
			if _, exists := element["elbowed"]; !exists {
				element["elbowed"] = false
			}
		}
	case "text":
		text, _ := element["text"].(string)
		textDefaults := map[string]any{"originalText": text, "fontSize": 20, "fontFamily": 5, "textAlign": "left", "verticalAlign": "top", "containerId": nil, "autoResize": true, "lineHeight": 1.25}
		for key, value := range textDefaults {
			if _, exists := element[key]; !exists {
				element[key] = value
			}
		}
	case "freedraw":
		if _, exists := element["points"]; !exists {
			element["points"] = []any{[]any{0, 0}, []any{1, 1}}
		}
		if _, exists := element["pressures"]; !exists {
			element["pressures"] = []any{}
		}
		if _, exists := element["simulatePressure"]; !exists {
			element["simulatePressure"] = true
		}
	case "image":
		imageDefaults := map[string]any{"status": "saved", "scale": []any{1, 1}, "crop": nil}
		for key, value := range imageDefaults {
			if _, exists := element[key]; !exists {
				element[key] = value
			}
		}
	case "frame", "magicframe":
		if _, exists := element["name"]; !exists {
			element["name"] = nil
		}
	}
	element["updated"] = time.Now().UnixMilli()
}

func bumpElementVersion(element map[string]any) {
	version := int64(0)
	switch current := element["version"].(type) {
	case json.Number:
		version, _ = current.Int64()
	case float64:
		version = int64(current)
	case int:
		version = int64(current)
	case int64:
		version = current
	}
	element["version"] = version + 1
	element["versionNonce"] = time.Now().UnixNano() & 0x7fffffff
	element["updated"] = time.Now().UnixMilli()
}
