// SPDX-License-Identifier: Apache-2.0

package install

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The helper gets a commit only after readiness. A timeout, a rejected image or
// a lost response leaves the decision pipe empty, even if Ready arrives later.
func TestConfirmHandoff(t *testing.T) {
	var decision bytes.Buffer
	require.NoError(t, confirmHandoff(t.Context(), strings.NewReader(`{"ready":true}`), &decision, time.Second))
	require.Equal(t, []byte{1}, decision.Bytes())
	decision.Reset()
	require.Error(t, confirmHandoff(t.Context(), strings.NewReader(`{"error":"verification failed"}`), &decision, time.Second))
	require.Error(t, confirmHandoff(t.Context(), strings.NewReader(""), &decision, time.Second))
	r, w := io.Pipe()
	defer r.Close()
	require.ErrorContains(t, confirmHandoff(t.Context(), r, &decision, time.Millisecond), "timed out")
	_, err := io.WriteString(w, `{"ready":true}`)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.Empty(t, decision.Bytes())
}
