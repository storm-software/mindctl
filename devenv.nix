{ pkgs, config, ... }:
let
  docker = "${config.devenv.state}/docker";
in
{
  name = "storm-software/mindctl";

  dotenv = {
    enable = true;
    filename = [
      ".env"
      ".env.local"
    ];
    disableHint = true;
  };

  languages.python.directory = "sidecar/laya";

  # Rootless Docker (with buildx and compose) for building the Dockerfile
  # locally. Start the daemon with `devenv up -d dockerd`; the shell's docker
  # CLI reaches it through DOCKER_HOST. Images live in .devenv/state/docker.
  # Needs a subuid/subgid range for the user and newuidmap/newgidmap on the host.
  packages = [ pkgs.docker ];
  env.DOCKER_HOST = "unix://${docker}/docker.sock";
  processes.dockerd.exec = ''
    mkdir -p ${docker}
    # Own rootlesskit state, so it can run beside other rootless daemons.
    export DOCKERD_ROOTLESS_ROOTLESSKIT_STATE_DIR=${docker}/rootlesskit
    exec dockerd-rootless --host="$DOCKER_HOST" --data-root=${docker}/data \
      --exec-root=${docker}/exec --pidfile=${docker}/docker.pid
  '';
}
