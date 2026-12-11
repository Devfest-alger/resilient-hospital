package staff

import (
	"slices"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// Action is something a person may be allowed to do.
type Action string

const (
	ManageStaff   Action = "staff.manage"
	ManagePeers   Action = "peers.manage"
	ManageBackups Action = "backups.manage"
	ViewAudit     Action = "audit.view"

	ReadIdentity Action = "patient.identity.read" // who the patient is, and their stay
	ReadClinical Action = "patient.clinical.read" // results, diagnoses, care notes
	Register     Action = "patient.register"
	// OpenProvisional opens a patient with no papers. Only in maternity,
	// which is also the emergency (M1-02): see CanIn.
	OpenProvisional Action = "patient.provisional"
	WriteStay       Action = "stay.write"
	Discharge       Action = "stay.discharge" // by the responsible team's doctor (M1-07)
	WriteBeds       Action = "beds.write"
	Appointments    Action = "appointments.write"
	WriteCare       Action = "care.write"
	MakeRequest     Action = "request.create"
	ShareFile       Action = "file.share"
	AskTransfer     Action = "transfer.create"
	ConfirmMove     Action = "transfer.confirm"
	GiveMedicine    Action = "medicine.give"
	Collect         Action = "specimen.collect"
	AcceptPatient   Action = "handover.accept"

	ReceiveSpecimen Action = "specimen.receive"
	EnterResult     Action = "result.enter"
	VerifyResult    Action = "result.verify"
	ReleaseResult   Action = "result.release"
	CorrectResult   Action = "result.correct"
	Dispense        Action = "medicine.dispense"
	WriteStock      Action = "stock.write"
	ScheduleImaging Action = "imaging.schedule"
	PerformImaging  Action = "imaging.perform"
	ReportImaging   Action = "imaging.report"
)

type role struct {
	departments []string // where the role exists
	actions     []Action // everything else is refused
}

// Administrator manages staff and sees no medical content, so it is never
// combined with another role.
const Administrator = "administrator"

// roles are fixed, as in M0-03.
var roles = map[string]role{
	Administrator: {[]string{config.Gateway},
		[]Action{ManageStaff, ManagePeers, ManageBackups, ViewAudit}},
	"guard_director": {[]string{config.Gateway},
		[]Action{ConfirmMove}},
	"admission_clerk": {[]string{"admission"},
		[]Action{ReadIdentity, Register, WriteStay, WriteBeds, Appointments}},
	"doctor": {[]string{"maternity", "surgery"},
		[]Action{ReadIdentity, ReadClinical, WriteCare, MakeRequest, ShareFile, AskTransfer, OpenProvisional, Discharge}},
	"nurse": {[]string{"maternity", "surgery"}, // and midwife
		[]Action{ReadIdentity, ReadClinical, WriteCare, GiveMedicine, Collect, AcceptPatient, OpenProvisional}},
	"lab_technician": {[]string{"laboratory"},
		[]Action{ReadIdentity, ReceiveSpecimen, EnterResult}},
	"lab_doctor": {[]string{"laboratory"},
		[]Action{ReadIdentity, VerifyResult, ReleaseResult, CorrectResult}},
	"pharmacist": {[]string{"pharmacy"},
		[]Action{ReadIdentity, Dispense, WriteStock}},
	"radiology_staff": {[]string{"radiology"},
		[]Action{ReadIdentity, ScheduleImaging, PerformImaging, ReportImaging}},
}

// RoleIn is a role in one department.
type RoleIn struct {
	Role       string `json:"role"`
	Department string `json:"department"`
}

func (r RoleIn) valid() bool { return slices.Contains(roles[r.Role].departments, r.Department) }

// can reports whether any of these roles allows an action.
func can(in []RoleIn, a Action) bool {
	return slices.ContainsFunc(in, func(r RoleIn) bool { return slices.Contains(roles[r.Role].actions, a) })
}
