// Package access decides who may read what. An error while checking access
// means "denied".
//
// A hospital that asks for a patient's file shows a permission: a statement
// signed by the hospital holding the file, for one file, one receiver and a
// limited time. The holder checks its own signature, so nobody else can invent
// one. The rules are in rules.cedar, checked against rules.cedarschema.
//
// This is the check between hospitals. The role of each person inside a
// hospital is checked by that hospital.
package access
