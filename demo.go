package main

import (
	"context"
	"fmt"
)

// seedDemo fills an empty database with fictional families for local development.
func seedDemo(ctx context.Context, st *store) error {
	groups, err := st.Groups(ctx)
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		for _, g := range []struct {
			name   string
			guests [][3]string
		}{
			{"Família Almeida", [][3]string{{"Marta Almeida", "yes"}, {"João Almeida", "yes", "Sem lactose"}, {"Clara Almeida", "no"}}},
			{"Família Barbosa", [][3]string{{"Rita Barbosa"}, {"Paulo Barbosa"}, {"Lia Barbosa"}}},
			{"Família Moura", [][3]string{{"Célia Moura", "yes", "Vegetariana"}, {"Davi Moura", "yes"}}},
			{"Família Nogueira", [][3]string{{"Inês Nogueira"}, {"Tomás Nogueira"}}},
			{"Amigos da faculdade", [][3]string{{"Bruno Lima", "yes"}, {"Carol Dias"}, {"Nara Freitas", "yes", "Alergia a camarão"}}},
		} {
			gid, err := st.AddGroup(ctx, g.name)
			if err != nil {
				return err
			}
			for _, p := range g.guests {
				id, err := st.AddGuest(ctx, gid, p[0])
				if err != nil {
					return err
				}
				if err := st.SaveAnswers(ctx, gid, []guest{{ID: id, Answer: p[1], Diet: p[2]}}); err != nil {
					return err
				}
			}
		}
		if groups, err = st.Groups(ctx); err != nil {
			return err
		}
		verse := "O amor é paciente, o amor é bondoso. Tudo sofre, tudo crê, tudo espera, tudo suporta.\n1 Coríntios 13"
		if err := st.SetMessage(ctx, groups[0].Guests[0].ID, verse); err != nil {
			return err
		}
	}
	password := newToken()[:16]
	if err := st.SetPassword(ctx, "demo@example.com", hashPassword(password)); err != nil {
		return err
	}
	fmt.Printf("\nDemo login: demo@example.com / %s (new on every start)\n", password)
	for _, g := range groups {
		fmt.Printf("  /i/%s  %s\n", g.Token, g.Name)
	}
	fmt.Println()
	return nil
}
