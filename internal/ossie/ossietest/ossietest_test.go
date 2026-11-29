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

func TestTheOracleTellsAValidModel(t *testing.T) {
	Model(t, `{"version": "0.3.0.dev0", "name": "m", "datasets": [{"name": "a", "source": "s.a"}]}`)

	probe := &testing.T{}
	Model(probe, `{"version": "0.3.0.dev0", "name": "m", "datasets": [{"name": "a"}]}`)
	if !probe.Failed() {
		t.Error("a dataset with no source passed")
	}
	probe = &testing.T{}
	Model(probe, `{"version": "0.3.0.dev0", "name": "m", "datasets": [{"name": "a", "source": "s.a", "status": "draft"}]}`)
	if !probe.Failed() {
		t.Error("a key Ossie does not define passed")
	}
}
