// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build tools

package sessions

// Imports every session backend's packages, so go.mod and go.sum stay tidy
// whichever backend sessions.go uses. The "tools" build tag keeps these
// packages out of the binary.
import (
	_ "cloud.google.com/go/agentplatform"
	_ "cloud.google.com/go/agentplatform/types"
	_ "google.golang.org/api/option"
	_ "google.golang.org/genai"

	_ "google.golang.org/adk/v2/session/vertexai"
)
