package processor

import "strings"

// clipNameReplacer turns a species name into the first part of a clip file name.
// BatSpot has a class for two species, "Myotis brandtii/mystacinus": its slash
// would put the clip in a folder of its own.
var clipNameReplacer = strings.NewReplacer(" ", "_", "/", "-")
