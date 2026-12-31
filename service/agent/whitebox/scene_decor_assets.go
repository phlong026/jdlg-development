package whitebox

// Local accessory coordinates are in metres, with the support at Z=0.
// Use the existing swept profiles and palette so fine parts remain present
// in the depth buffer, shadow rays and all cameras of the same floor.
func decorAsset(id int, site decorSite) []Face {
	m := furnitureMesh{id: id}
	solid := func(code uint16, x, y, z, w, d, h float64, oval bool, profile ...[2]float64) {
		m.tone = studioFinishTag + uint8(code)
		b := furnitureBlock{lo: Vec{x - .5*w, y - .5*d, z}, hi: Vec{x + .5*w, y + .5*d, z + h}, oval: oval}
		if len(profile) > 0 {
			m.loft(b, .004, 3, profile)
			return
		}
		m.rounded(b, .004, .001, 2)
	}
	// Sloping reeds and pens share the same narrow stem geometry.
	stem := func(code uint16, x, y, z, lean, h, d float64) {
		start := len(m.faces)
		solid(code, x, y, z, d, d, h, true, [2]float64{0, 1}, [2]float64{1, 1})
		for i := start; i < len(m.faces); i++ {
			f := &m.faces[i]
			for _, v := range []*Vec{&f.A, &f.B, &f.C} {
				v[0] += lean * (v[2] - z) / h
			}
		}
	}
	switch site.kind {
	case "diffuser":
		solid(champagne, 0, 0, 0, .055, .055, .078, true, [2]float64{0, .86}, [2]float64{.06, 1}, [2]float64{.78, 1}, [2]float64{.92, .46}, [2]float64{1, .46})
		solid(charcoal, 0, 0, .078, .029, .029, .012, true)
		for i := -2; i <= 2; i++ {
			stem(oak, float64(i)*.004, 0, .09, float64(i)*.019, .127-.007*float64(i*i), .003)
		}
	case "soap":
		solid(ceramic, 0, 0, 0, .09, .052, .014, true, [2]float64{0, .65}, [2]float64{.7, 1}, [2]float64{1, 1})
		solid(stone, 0, 0, .014, .067, .043, .022, true)
	case "vase":
		solid(ceramic, 0, 0, 0, .126, .126, .185, true, [2]float64{0, .58}, [2]float64{.08, .7}, [2]float64{.32, .97}, [2]float64{.5, 1}, [2]float64{.7, .85}, [2]float64{.9, .36}, [2]float64{1, .39})
		solid(champagne, 0, 0, .185, .052, .052, .007, true)
		for i := -1; i <= 1; i++ {
			x := float64(i)
			h := .12 - .04*x*x
			stem(oak, x*.01, 0, .192, x*.056, h, .004)
			solid(linen, x*.066, 0, .192+h, .042, .043, .045, true, [2]float64{0, .33}, [2]float64{.52, 1}, [2]float64{1, .65})
		}
	case "fruit":
		solid(oak, 0, 0, 0, .21, .21, .035, true, [2]float64{0, .62}, [2]float64{.65, .95}, [2]float64{1, 1})
		for _, p := range [][2]float64{{-.039, -.019}, {.039, -.02}, {0, .043}} {
			solid(champagne, p[0], p[1], .035, .066, .065, .06, true, [2]float64{0, .43}, [2]float64{.17, .78}, [2]float64{.5, 1}, [2]float64{.82, .75}, [2]float64{1, .38})
		}
	case "books":
		for i, cover := range []uint16{blueLinen, stone} {
			z := float64(i) * .031
			w := .236 - float64(i)*.02
			d := .174 - float64(i)*.02
			solid(cover, 0, 0, z, w, d, .004, false)
			solid(ivory, 0, 0, z+.004, w-.005, d-.005, .023, false)
			solid(cover, 0, 0, z+.027, w, d, .004, false)
		}
	case "pencils":
		solid(stone, 0, 0, 0, .078, .078, .098, true)
		for i := -1; i <= 1; i++ {
			stem(charcoal, .013*float64(i), 0, .098, .018*float64(i), .065+.012*float64(i), .008)
		}
	case "lamp":
		solid(oak, 0, 0, 0, .149, .149, .025, true)
		solid(champagne, 0, 0, .025, .024, .024, .159, true)
		solid(linen, 0, 0, .184, .226, .226, .15, true, [2]float64{0, 1}, [2]float64{.14, .99}, [2]float64{.93, .72}, [2]float64{1, .70})
	}
	for i := range m.faces {
		f := &m.faces[i]
		for _, v := range []*Vec{&f.A, &f.B, &f.C} {
			if site.swap {
				v[0], v[1] = -v[1], v[0]
			}
			*v = studioPoint(site.point, *v, 1)
		}
	}
	return m.faces
}
