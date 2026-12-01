package core

import (
	"bytes"
	"context"
	"testing"

	"9itchi-resume-api/models/api"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContactURL(t *testing.T) {
	assert.Equal(t, "https://linkedin.com/in/jane", contactURL(" https://linkedin.com/in/jane "))
	assert.Equal(t, "http://site.tn", contactURL("http://site.tn"))
	assert.Equal(t, "https://github.com/jane", contactURL("github.com/jane"))
	assert.Equal(t, "https://www.jane.dev", contactURL("www.jane.dev"))
	assert.Empty(t, contactURL("javascript:alert(1)"))
	assert.Empty(t, contactURL("my portfolio"))
}

// Every layout and contact style makes the contact links clickable in the PDF.
func TestPDFContactLinksAreClickable(t *testing.T) {
	for _, layout := range []string{"classic", "modern", "compact", "sidebar", "split", "banner"} {
		for _, sep := range []string{"", "bar", "icon"} {
			t.Run(layout+"/"+sep, func(t *testing.T) {
				c := sampleContent()
				c.Contact.Links = []string{"linkedin.com/in/jane", "https://github.com/jane"}
				c.Style = &api.CVStyle{Separator: sep}
				out, err := NewPDFExporter().Render(context.Background(), c, layout, RenderOptions{})
				require.NoError(t, err)
				assert.True(t, bytes.Contains(out, []byte("(https://linkedin.com/in/jane)")), "linkedin link")
				assert.True(t, bytes.Contains(out, []byte("(https://github.com/jane)")), "github link")
			})
		}
	}
}
