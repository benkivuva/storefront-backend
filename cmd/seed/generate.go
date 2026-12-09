package main

import (
	"fmt"
	"math/rand/v2"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type generatedCategory struct {
	slug        string
	name        string
	skuPrefix   string
	taxClass    domain.TaxClass
	nouns       []string
	description string
}

var generatedCategories = []generatedCategory{
	{
		slug:      "electronics",
		name:      "Electronics",
		skuPrefix: "ELC",
		taxClass:  domain.TaxStandard16,
		nouns: []string{
			"Wireless Earbuds", "Bluetooth Speaker", "Laptop Sleeve", "Smart Watch",
			"USB-C Charger", "Noise-Cancelling Headphones", "Portable Monitor", "Mechanical Keyboard",
		},
		description: "Reliable electronics for work and home.",
	},
	{
		slug:      "groceries",
		name:      "Groceries",
		skuPrefix: "GRO",
		taxClass:  domain.TaxZeroRated,
		nouns: []string{
			"Maize Flour", "Cooking Oil", "Rice", "Sugar", "Wheat Flour",
			"Tea Leaves", "Lentils", "Peanut Butter",
		},
		description: "Everyday grocery staple for the kitchen.",
	},
	{
		slug:      "beverages",
		name:      "Beverages",
		skuPrefix: "BEV",
		taxClass:  domain.TaxStandard16,
		nouns: []string{
			"Sparkling Water", "Orange Juice", "Coffee Beans", "Herbal Tea",
			"Cola", "Mango Drink", "Mineral Water", "Energy Drink",
		},
		description: "Chilled beverage, ready to serve.",
	},
	{
		slug:      "household",
		name:      "Household",
		skuPrefix: "HSE",
		taxClass:  domain.TaxStandard16,
		nouns: []string{
			"Laundry Detergent", "Dish Soap", "Storage Box", "Glass Cleaner",
			"Broom Set", "Trash Bags", "Food Container", "Cleaning Cloth",
		},
		description: "Durable household essential for daily use.",
	},
	{
		slug:      "pharmacy",
		name:      "Pharmacy",
		skuPrefix: "PHA",
		taxClass:  domain.TaxExempt,
		nouns: []string{
			"Vitamin C Tablets", "Pain Relief Gel", "Cough Syrup", "First Aid Kit",
			"Antiseptic Cream", "Oral Rehydration Salts", "Allergy Tablets", "Thermometer",
		},
		description: "Pharmacy-grade health and wellness item.",
	},
	{
		slug:      "fashion",
		name:      "Fashion",
		skuPrefix: "FAS",
		taxClass:  domain.TaxStandard16,
		nouns: []string{
			"Cotton T-Shirt", "Denim Jacket", "Running Shoes", "Leather Belt",
			"Canvas Backpack", "Wool Scarf", "Baseball Cap", "Casual Shorts",
		},
		description: "Everyday fashion piece with a comfortable fit.",
	},
	{
		slug:      "sports",
		name:      "Sports",
		skuPrefix: "SPO",
		taxClass:  domain.TaxStandard16,
		nouns: []string{
			"Yoga Mat", "Resistance Bands", "Water Bottle", "Dumbbell Set",
			"Football", "Jump Rope", "Gym Gloves", "Foam Roller",
		},
		description: "Sports and fitness equipment for active days.",
	},
	{
		slug:      "books",
		name:      "Books",
		skuPrefix: "BOO",
		taxClass:  domain.TaxZeroRated,
		nouns: []string{
			"Notebook", "Fiction Novel", "Cookbook", "Children's Storybook",
			"Business Guide", "Science Workbook", "Travel Guide", "Sketch Pad",
		},
		description: "Books and stationery for readers and learners.",
	},
}

var generatedAdjectives = []string{
	"Premium", "Everyday", "Compact", "Smart", "Classic",
	"Eco", "Deluxe", "Essential", "Portable", "Modern",
}

// generateCatalog builds n deterministic pseudo-random products with varied
// names, SKUs, categories, descriptions, prices, and stock levels. A fixed seed
// keeps the dataset stable across runs so pagination tests are reproducible.
func generateCatalog(n int) []seedProduct {
	if n <= 0 {
		return nil
	}

	rng := rand.New(rand.NewPCG(2026, 120))
	out := make([]seedProduct, 0, n)
	for i := 0; i < n; i++ {
		cat := generatedCategories[i%len(generatedCategories)]
		adjective := generatedAdjectives[rng.IntN(len(generatedAdjectives))]
		noun := cat.nouns[rng.IntN(len(cat.nouns))]

		// Spread prices from KES 50 to KES 65,000, rounded to whole shillings,
		// so both price sorting directions have useful data.
		priceMinor := 5_000 + rng.Int64N(6_495_000)
		priceMinor = (priceMinor / 100) * 100

		out = append(out, seedProduct{
			SKU:          fmt.Sprintf("GEN-%s-%03d", cat.skuPrefix, i+1),
			Name:         fmt.Sprintf("%s %s %03d", adjective, noun, i+1),
			Description:  fmt.Sprintf("%s %s. %s", adjective, noun, cat.description),
			CategorySlug: cat.slug,
			CategoryName: cat.name,
			PriceMinor:   priceMinor,
			TaxClass:     cat.taxClass,
			Stock:        rng.IntN(250),
		})
	}
	return out
}
