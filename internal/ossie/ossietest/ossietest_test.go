package ossietest

import "testing"

func TestTheOracleTellsValidFromInvalid(t *testing.T) {
	Ontology(t, `{"version": "0.3.0.dev0", "name": "t", "ontology": [{"concept": "note", "type": "EntityType"}]}`)

	probe := &testing.T{}
	Ontology(probe, `{"version": "0.3.0.dev0", "name": "t", "ontology": [{"concept": "note", "type": "Thing"}]}`)
	if !probe.Failed() {
		t.Error("an invalid document passed")
	}
}
