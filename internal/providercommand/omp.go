package providercommand

// OMPCLIArgs removes only a trailing RPC session mode from a configured OMP
// argument prefix. The returned copy can be extended without changing the launch.
func OMPCLIArgs(args []string) []string {
	end := len(args)
	if end >= 2 && args[end-2] == "--mode" && (args[end-1] == "rpc" || args[end-1] == "rpc-ui") {
		end -= 2
	} else if end > 0 && (args[end-1] == "--mode=rpc" || args[end-1] == "--mode=rpc-ui") {
		end--
	}
	return append([]string(nil), args[:end]...)
}
