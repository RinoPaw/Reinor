# Linux Agent

Install the verified Agent as `~/.local/bin/reinor` for the intended user.
Set REINOR_GATEWAY to your HTTPS origin and REINOR_DEVICE to an alias.
Enroll once and approve the matching request on your gateway.

```sh
reinor join --enroll-only
reinor status
mkdir -p ~/.config/systemd/user
install -m644 deploy/rinomesh-agent-linux.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now rinomesh-agent-linux.service
```

The user service starts the unique approved enrollment. With multiple
enrollments, set an ExecStart override with `run --device YOUR_ALIAS`.
It executes commands as this user. Check the user journal and confirm
the expected device is online. A user manager must be running for the
service to operate. Disable any previous startup job before switching.
