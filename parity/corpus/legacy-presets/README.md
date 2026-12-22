# The shipped presets in khub's vocabulary

`build-hub/ontology.yaml` and `firm-ops/ontology.yaml` are the two shipped
presets as they were authored before they moved to Apache Ossie. Tests hold the
Ossie presets under `presets/` resolving to the same schema as these files, so
a change to a shipped ontology is made in both places or the test says why not.
