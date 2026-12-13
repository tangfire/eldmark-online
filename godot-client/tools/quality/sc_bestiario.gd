extends RefCounted
## Quality capture bench, ART-77 (area [code]bestiario[/code]): the bestiary gallery ([code]scenes/tests/bestiary_gallery.tscn[/code]),
## one capture of the whole stage and one of each family's row, with the real nameplates and the name of every variant in English
## and in Spanish under its body.

var d: Variant


func run(drv: Variant) -> void:
	d = drv
	var gallery: Node = d.main
	await d.wait(1.5)
	d.note("bestiario: %d variantes en %s" % [gallery.entries.size(), gallery.get_rows()])
	gallery.frame_all()
	await d.frames(10)
	await d.shot("bestiario/galeria_completa.png", "Todas las variantes del nivel 1 al 10 en fila por familia, con su placa y su nombre en inglés y en español", "scenes/tests/bestiary_gallery.tscn, cámara general")
	for family: StringName in gallery.get_rows():
		gallery.frame_row(family)
		await d.frames(10)
		await d.shot("bestiario/familia_%s.png" % family, "Familia %s del bestiario (T1), de menor a mayor rango" % family, "scenes/tests/bestiary_gallery.tscn, cámara de la fila")
