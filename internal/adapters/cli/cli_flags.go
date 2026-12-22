package cli

type stringSliceValue struct {
	items []string
}

func newStringSliceValue() *stringSliceValue {
	return &stringSliceValue{}
}

type optionalStringValue struct {
	item *string
}

func newOptionalStringValue() *optionalStringValue {
	return &optionalStringValue{}
}

type optionalIntValue struct {
	value *int
	set   bool
}

func newOptionalIntValue() *optionalIntValue {
	return &optionalIntValue{}
}

type optionalBoolValue struct {
	value *bool
	set   bool
}

func newOptionalBoolValue() *optionalBoolValue {
	return &optionalBoolValue{}
}
