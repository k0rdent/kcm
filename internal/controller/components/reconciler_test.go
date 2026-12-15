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

package components

import (
	"testing"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	"github.com/stretchr/testify/require"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	"github.com/K0rdent/kcm/internal/helm"
)

func Test_getHelmReleaseReconcileOpts_DisableWait(t *testing.T) {
	for _, dw := range []helm.DisableWait{{}, {Install: true}, {Upgrade: true}, {Install: true, Upgrade: true}} {
		comp := component{
			name:            "provider",
			installSettings: &helmcontrollerv2.Install{CRDs: helmcontrollerv2.CreateReplace},
			upgradeSettings: &helmcontrollerv2.Upgrade{CRDs: helmcontrollerv2.CreateReplace},
		}

		opts := getHelmReleaseReconcileOpts(&kcmv1.Management{}, comp, &kcmv1.ProviderTemplate{}, ReconcileComponentsOpts{DisableWait: dw})

		// always set, also when false: nil would leave a value an earlier setting wrote
		require.NotNil(t, opts.DisableWait, "%+v", dw)
		require.Equal(t, dw, *opts.DisableWait)
		// the component's own install and upgrade settings stay as they are
		require.Equal(t, comp.installSettings, opts.Install)
		require.Equal(t, comp.upgradeSettings, opts.Upgrade)
	}
}
