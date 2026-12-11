package hospital

// Some steps carry data: the lab's specimen and verified result, the
// quantity dispensed, a room and time, an imaging report. Each such step has
// its own call, and every node checks that a step carries exactly the data
// its kind and name call for, and nothing else.

// wanted is the data a step must carry, or "" for none.
func wanted(r Request, step string) string {
	switch {
	case r.Kind == "lab" && step == "collected":
		return "specimen"
	case r.Kind == "lab" && step == "released":
		return "result"
	case r.Kind == "lab" && step == "entered":
		return "entered" // carries nothing, but has its own call
	case r.Kind == "medicine" && step == "dispensed" && r.Medicine != "":
		return "dispensed"
	case (r.Kind == "imaging" || r.Kind == "surgery") && step == "scheduled":
		return "slot"
	case r.Kind == "imaging" && step == "released":
		return "report"
	case r.Kind == "surgery" && step == "ready":
		return "readiness"
	case r.Kind == "surgery" && step == "started":
		return "started" // carries a reason when an item is missing
	}
	return ""
}

// carried is the data d carries: "" for none, "many" for more than one.
func (d requestData) carried() string {
	var got []string
	if d.Specimen != nil {
		got = append(got, "specimen")
	}
	if d.Result != nil {
		got = append(got, "result")
	}
	if d.Dispensed != 0 {
		got = append(got, "dispensed")
	}
	if d.Slot != nil {
		got = append(got, "slot")
	}
	if d.Report != nil {
		got = append(got, "report")
	}
	if d.Readiness != nil {
		got = append(got, "readiness")
	}
	switch len(got) {
	case 0:
		return ""
	case 1:
		return got[0]
	}
	return "many"
}

// dataStep: the step has its own call, so the plain step call refuses it.
func dataStep(r Request, step string) bool {
	return wanted(r, step) != ""
}

// stepData checks the data a step carries.
func stepData(r Request, step string, d requestData) bool {
	want := wanted(r, step)
	if want == "entered" || want == "started" {
		if d.carried() != "" {
			return false
		}
		// Starting with an item missing needs a reason.
		return want == "entered" || len(missing(r)) == 0 || d.Reason != ""
	}
	if d.carried() != want {
		return false
	}
	switch want {
	case "specimen":
		return d.Specimen.valid()
	case "result":
		return d.Result.valid()
	case "dispensed":
		return d.Dispensed >= 1 && d.Dispensed <= r.Quantity // between one unit and what was asked
	case "slot":
		return d.Slot.valid()
	case "report":
		return d.Report.valid()
	case "readiness":
		return d.Readiness.valid()
	}
	return true
}
