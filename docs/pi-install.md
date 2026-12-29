# Installing the jig on the Pi

One step, from this repo on your machine, with SSH access to the Pi and passwordless `sudo` there:

    make deploy PI=user@pi

It builds the service, copies it over and runs `deploy/pi-setup.sh` on the Pi as root. Run it again at any time, to update the service
or to check the Pi: it prints one `changed:` line for each thing it had to change, or `nothing changed`. It keeps the tokens and the bench
config, and prints a token only when the Pi has none:

    token: 3f2a...
    on your machine: echo <token> | jig login http://192.168.2.97:8080

Then `jig health` works from your machine. What the install changes, and how to undo each part, is in
[installed-software.md](installed-software.md).

## If the install fails

It shows the steps it had done, then the error, and ends with a non-zero status. Fix the cause and run it again; it leaves nothing behind that
is in the way. When it had started to change the network configuration, it says that the Pi undoes that change within 90 seconds.

It needs the ports 8080 and 8081 for the service, and 1883 and 18830 for the MQTT broker, and stops with the name of the program when
another one listens on them, at any address. It succeeds only when `jigd` itself listens on 8080 and 8081.

## If SSH stops working

The install tells NetworkManager to leave `wlan0` alone; `eth0` keeps its configuration. In case that cuts off SSH anyway, the Pi undoes
the change by itself 90 seconds later, unless the install has confirmed it with a new SSH connection by then. `JIG_INSTALL_CONFIRM=no`
skips the confirmation, to try the rollback:

    JIG_INSTALL_CONFIRM=no deploy/install.sh user@pi

## After the install

- The service starts on boot and is restarted 1 second after a crash: `systemctl status jigd`, `journalctl -u jigd`.
- The bench config is `/etc/jig/bench.yaml`. Restart the service after changing it.
- Tokens: `sudo /opt/jig/jigd token create|list|revoke <name>`.
