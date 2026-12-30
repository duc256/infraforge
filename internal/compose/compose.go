// Package compose compiles an execution plan into a Docker Compose document.
package compose

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/duc256/infraforge/internal/planner"
)

const (
	// PasswordVariable is interpolated by Compose, so the generated file that
	// stays on disk never contains the database password.
	PasswordVariable = "INFRAFORGE_DB_PASSWORD"
	// AppPasswordVariable is the same for the API's restricted database role.
	AppPasswordVariable = "INFRAFORGE_APP_PASSWORD"
	// RunLabel marks every resource with its run, in addition to Compose's
	// own project label.
	RunLabel = "local.infraforge.run"

	databaseName = "catalog"
	databaseUser = "catalog" // owns the schema; never used by the API
	// ApplicationRole can only read the products table.
	ApplicationRole = "catalog_app"
	stateVolume     = "db-data"
	seedConfig      = "catalog-seed"
)

// Images are the trusted image references chosen by InfraForge, never by input.
type Images struct {
	API      string `json:"catalog_api"`
	Balancer string `json:"load_balancer"`
	Database string `json:"postgresql"`
}

type file struct {
	Name     string             `json:"name"`
	Services map[string]service `json:"services"`
	Networks map[string]network `json:"networks"`
	Volumes  map[string]volume  `json:"volumes"`
	Configs  map[string]config  `json:"configs"`
}

type service struct {
	Image         string               `json:"image"`
	Command       []string             `json:"command,omitempty"`
	Environment   map[string]string    `json:"environment"`
	CPUs          float64              `json:"cpus"`
	MemLimit      string               `json:"mem_limit"`
	MemswapLimit  string               `json:"memswap_limit"`
	PidsLimit     int                  `json:"pids_limit"`
	Restart       string               `json:"restart"`
	ReadOnly      bool                 `json:"read_only,omitempty"`
	CapDrop       []string             `json:"cap_drop,omitempty"`
	SecurityOpt   []string             `json:"security_opt"`
	Networks      []string             `json:"networks"`
	Ports         []port               `json:"ports,omitempty"`
	Volumes       []mount              `json:"volumes,omitempty"`
	Configs       []configRef          `json:"configs,omitempty"`
	DependsOn     map[string]condition `json:"depends_on,omitempty"`
	Healthcheck   healthcheck          `json:"healthcheck"`
	Logging       logging              `json:"logging"`
	Labels        map[string]string    `json:"labels"`
	StopGraceTime string               `json:"stop_grace_period"`
}

type port struct {
	Target   int    `json:"target"`
	HostIP   string `json:"host_ip"`
	Protocol string `json:"protocol"`
}

type mount struct {
	Type   string `json:"type"`
	Source string `json:"source"`
	Target string `json:"target"`
}

type configRef struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type condition struct {
	Condition string `json:"condition"`
}

type healthcheck struct {
	Test          []string `json:"test"`
	Interval      string   `json:"interval"`
	Timeout       string   `json:"timeout"`
	Retries       int      `json:"retries"`
	StartPeriod   string   `json:"start_period"`
	StartInterval string   `json:"start_interval"`
}

type logging struct {
	Driver  string            `json:"driver"`
	Options map[string]string `json:"options"`
}

type network struct {
	Internal bool              `json:"internal,omitempty"`
	Labels   map[string]string `json:"labels"`
}

type volume struct {
	Labels map[string]string `json:"labels"`
}

type config struct {
	Content string `json:"content"`
}

// Compile renders the plan as Compose JSON (a subset of YAML). Output is
// deterministic for equal inputs.
func Compile(p *planner.Plan, project string, images Images) ([]byte, error) {
	labels := map[string]string{RunLabel: project}
	f := file{
		Name:     project,
		Services: map[string]service{},
		Networks: map[string]network{"data": {Internal: true, Labels: labels}, "edge": {Labels: labels}},
		Volumes:  map[string]volume{stateVolume: {Labels: labels}},
		Configs:  map[string]config{seedConfig: {Content: seedSQL(p)}},
	}
	for _, s := range p.Services {
		mem := fmt.Sprintf("%dm", s.MemoryMiB)
		c := service{
			CPUs:     float64(s.CPUMillicores) / 1000,
			MemLimit: mem, MemswapLimit: mem, // equal values disable swap
			PidsLimit: 512, Restart: "no",
			SecurityOpt: []string{"no-new-privileges:true"},
			Networks:    s.Networks, Labels: labels, StopGraceTime: "5s",
			Logging: logging{"json-file", map[string]string{"max-size": "5m", "max-file": "1"}},
			// Probe quickly while starting, then rarely, so probes barely
			// disturb the measurement.
			Healthcheck: healthcheck{Interval: "30s", Timeout: "5s", Retries: 3, StartPeriod: "110s", StartInterval: "500ms"},
		}
		if len(s.DependsOn) > 0 {
			c.DependsOn = map[string]condition{}
			for _, d := range s.DependsOn {
				c.DependsOn[d] = condition{"service_healthy"}
			}
		}
		switch s.Role {
		case planner.RoleDatabase:
			c.Image = images.Database
			c.Command = []string{"postgres", "-c", "max_connections=" + strconv.Itoa(s.MaxConnections)}
			c.Environment = map[string]string{
				"POSTGRES_DB": databaseName, "POSTGRES_USER": databaseUser, "POSTGRES_PASSWORD": reference(PasswordVariable),
			}
			c.Volumes = []mount{{"volume", stateVolume, "/var/lib/postgresql"}}
			c.Configs = []configRef{{seedConfig, "/docker-entrypoint-initdb.d/10-catalog.sql"}}
			// During initialization PostgreSQL listens on its Unix socket only,
			// so a TCP probe succeeds only after seeding has finished.
			c.Healthcheck.Test = []string{"CMD", "pg_isready", "-q", "-h", "127.0.0.1", "-U", databaseUser, "-d", databaseName}
		case planner.RoleAPI:
			c.Image = images.API
			c.Environment = map[string]string{
				"PGHOST": "db", "PGPORT": strconv.Itoa(planner.DatabasePort), "PGDATABASE": databaseName,
				"PGUSER": ApplicationRole, "PGPASSWORD": reference(AppPasswordVariable), "PGSSLMODE": "disable",
				"DB_POOL_SIZE":  strconv.Itoa(s.DBPoolSize),
				"PRODUCT_COUNT": strconv.Itoa(p.Experiment.Dataset.ProductCount),
			}
			c.ReadOnly, c.CapDrop = true, []string{"ALL"}
			c.Healthcheck.Test = []string{"CMD", "/service", "healthcheck"}
		case planner.RoleBalancer:
			c.Image = images.Balancer
			c.Environment = map[string]string{"UPSTREAMS": strings.Join(s.Upstreams, ",")}
			c.ReadOnly, c.CapDrop = true, []string{"ALL"}
			c.Ports = []port{{Target: planner.ServicePort, HostIP: "127.0.0.1", Protocol: "tcp"}}
			c.Healthcheck.Test = []string{"CMD", "/service", "healthcheck"}
		default:
			return nil, fmt.Errorf("service %q has unknown role %q", s.Name, s.Role)
		}
		f.Services[s.Name] = c
	}
	out, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func reference(variable string) string {
	return "${" + variable + ":?must be supplied by infraforge}"
}

// seedSQL applies the contract's dataset formula and creates the API's
// read-only role. Only validated integers and a Compose variable reference are
// inserted into the text; the generated password is hexadecimal, so it cannot
// break out of the SQL literal.
func seedSQL(p *planner.Plan) string {
	d := p.Experiment.Dataset
	return fmt.Sprintf(`CREATE TABLE products (
  id integer PRIMARY KEY,
  name text NOT NULL,
  price_cents integer NOT NULL
);
INSERT INTO products (id, name, price_cents)
SELECT id, 'Product-' || id, 100 + ((id * 7919 + %[1]d::bigint) %% 100000)
FROM generate_series(1::bigint, %[2]d::bigint) AS id;
VACUUM ANALYZE products;
CREATE ROLE %[3]s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD '%[4]s';
REVOKE ALL ON DATABASE %[5]s FROM PUBLIC;
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT CONNECT ON DATABASE %[5]s TO %[3]s;
GRANT USAGE ON SCHEMA public TO %[3]s;
GRANT SELECT ON products TO %[3]s;
`, d.Seed, d.ProductCount, ApplicationRole, reference(AppPasswordVariable), databaseName)
}
