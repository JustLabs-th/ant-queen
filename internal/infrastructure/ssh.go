package infrastructure

import "strconv"

const defaultSSHPort = 22

// sshConnection is how the controller reaches one machine. Monitoring and lifecycle
// commands build their arguments from the same value, so a machine that was checked is
// the machine that is commanded: same address, port, account and pinned host keys.
type sshConnection struct {
	host, user, key, knownHosts string
	port                        int
}

func (n Node) sshPort() int {
	if n.SSHPort == 0 {
		return defaultSSHPort
	}
	return n.SSHPort
}

func nodeConnection(c Config, n Node) sshConnection {
	return sshConnection{host: n.Host, port: n.sshPort(), user: n.User, key: c.SSHKey, knownHosts: c.KnownHosts}
}

// args never includes sudo or a browser-supplied fragment: script is a fixed probe or
// an operator-configured path that was validated at startup.
func (s sshConnection) args(script string) []string {
	return []string{"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "IdentitiesOnly=yes", "-o", "UserKnownHostsFile=" + s.knownHosts, "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "ConnectTimeout=4", "-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes",
		"-p", strconv.Itoa(s.port), "-i", s.key, "-l", s.user, "--", s.host, script}
}
