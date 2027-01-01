import { expect, test } from 'vitest'
import { placeStops } from './path-layout'

const column = (title: string, ...keys: string[]) => ({ title, stops: keys.map((key) => ({ key, title: key })) })

test('puts what belongs to a stop in the middle next to it', () => {
  const { rows, height } = placeStops(
    [column('Person', 'alex', 'robin', 'sam'), column('Group', 'admins', 'family', 'friends'), column('Opens', 'nodekeep', 'photos', 'recipes', 'wiki')],
    [['alex', 'admins'], ['alex', 'family'], ['sam', 'family'], ['robin', 'friends']],
    [['admins', 'nodekeep'], ['family', 'photos'], ['family', 'recipes'], ['family', 'wiki'], ['friends', 'recipes']],
  )
  expect(height).toBe(4)
  expect(Object.fromEntries(rows[0])).toEqual({ alex: 0, sam: 1, robin: 3 })
  expect(Object.fromEntries(rows[1])).toEqual({ admins: 0, family: 1, friends: 3 })
  // Recipes stands at the last group that opens it, so that no other line crosses that one.
  expect(Object.fromEntries(rows[2])).toEqual({ nodekeep: 0, photos: 1, wiki: 2, recipes: 3 })
})

test('leaves space for what has no path, and for a stop without any', () => {
  const { rows, height } = placeStops([column('Person', 'alex', 'sam'), column('Group', 'admins', 'guests'), column('Opens')], [['alex', 'admins']], [])
  expect(height).toBe(3)
  expect(Object.fromEntries(rows[0])).toEqual({ alex: 0, sam: 2 })
  expect(Object.fromEntries(rows[1])).toEqual({ admins: 0, guests: 1 })
})
