package mapping

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseContentDropsListMarks(t *testing.T) {
	raw := []byte(`{"experience":[{"company":"Coachify","description":["- Conçu un pipeline","• Built an API","– Réduit de 30 %","-30 % de coûts","  * - Testé","-Développé une API","- -Testé"]}],"projects":[{"name":"P","description":["▪ Automatisé les tests"]}]}`)
	c := ParseContent(raw)
	assert.Equal(t, []string{"Conçu un pipeline", "Built an API", "Réduit de 30 %", "-30 % de coûts", "Testé", "Développé une API", "Testé"}, c.Experience[0].Description)
	assert.Equal(t, []string{"Automatisé les tests"}, c.Projects[0].Description)
}
