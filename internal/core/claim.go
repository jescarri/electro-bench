package core

// Claim is one driver's use of something that drivers share and that only one of them may use at a time, such as the
// Pi 4's radio, which WiFi and Bluetooth share. The core keeps claims without knowing what they are for.
type Claim struct {
	Resource string // such as "radio"; a refusal's code is <Resource>_in_use
	Driver   string // the driver that uses it
	Use      string // what for, such as "access_point"
	Free     string // the operation that ends that use, such as "wifi.off"; empty when the use ends by itself, as a scan does
	Why      string // why the resource cannot be shared, for the refusal's reason
}

// Claim takes cl.Resource for cl.Driver. The driver that holds it may claim it again, which replaces what it uses it for.
// While another driver holds it, Claim returns a refusal that names that driver, its use and how to end that use: the
// jig never ends one driver's work to start another's.
func (c *Core) Claim(cl Claim) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if held, ok := c.claims[cl.Resource]; ok && held.Driver != cl.Driver {
		next := "End that first with " + held.Free + "."
		if held.Free == "" {
			next = "That ends by itself; try again then."
		}
		e := Refuse(cl.Resource+"_in_use", held.Free == "", "The %s is in use by %s (%s), and %s. %s", cl.Resource, held.Driver,
			held.Use, cl.Why, next).With("holder", held.Driver).With("use", held.Use)
		if held.Free != "" {
			e = e.With("free", held.Free)
		}
		return e
	}
	if c.claims == nil {
		c.claims = map[string]Claim{}
	}
	c.claims[cl.Resource] = cl
	return nil
}

// Unclaim frees a resource that driver holds. It does nothing when another driver holds it, or none.
func (c *Core) Unclaim(resource, driver string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.claims[resource].Driver == driver {
		delete(c.claims, resource)
	}
}
