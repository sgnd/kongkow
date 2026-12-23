package dest

// canMakeIn says whether this user may make a folder in dir. Windows
// folder rights are access lists, which Go does not read, and Windows
// ignores the read-only attribute on a folder (Documents and Pictures
// often carry it), so an existing folder counts; a publish that is
// refused says why.
func canMakeIn(string) bool { return true }
