// Copyright 2026
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package crds loads the CRDs of the Helm charts for envtest.
package crds

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// Load reads every CRD of the given chart directories. The files are Helm
// templates: the lines with template expressions are dropped, and so is the
// conversion stanza, because envtest sets the conversion webhooks up itself.
func Load(dirs ...string) ([]*apiextv1.CustomResourceDefinition, error) {
	var crds []*apiextv1.CustomResourceDefinition
	for _, dir := range dirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("no CRDs found in %s", dir)
		}
		for _, f := range files {
			loaded, err := loadFile(f)
			if err != nil {
				return nil, fmt.Errorf("failed to load CRDs from %s: %w", f, err)
			}
			crds = append(crds, loaded...)
		}
	}
	return crds, nil
}

func loadFile(path string) ([]*apiextv1.CustomResourceDefinition, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var crds []*apiextv1.CustomResourceDefinition
	reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(render(b))))
	for {
		doc, err := reader.Read()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, err
		}
		crd := new(apiextv1.CustomResourceDefinition)
		if err := yaml.Unmarshal(doc, crd); err != nil {
			return nil, err
		}
		if crd.Name == "" {
			continue
		}
		crd.Spec.Conversion = nil
		crds = append(crds, crd)
	}
	return crds, nil
}

// render drops the lines with template expressions, which `make manifests`
// puts into the conversion stanza and the annotations only.
func render(in []byte) []byte {
	var out []string
	for line := range strings.SplitSeq(string(in), "\n") {
		if !strings.Contains(line, "{{") {
			out = append(out, line)
		}
	}
	return []byte(strings.Join(out, "\n"))
}
